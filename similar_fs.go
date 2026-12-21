package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var indexName = regexp.MustCompile(`^[0-9]+\.index$`)

type similarRelay struct {
	root   string
	uids   map[string]bool
	active chan struct{}
}

type similarFlags struct {
	root string
	uids map[string]bool
}

func (s *similarFlags) bind(flags *flag.FlagSet) {
	flags.StringVar(&s.root, "index-root", "", "absolute existing private similar index directory; unset disables similar")
	flags.Func("index-uid", "authorized numeric similar request UID; repeat for multiple UIDs", func(uid string) error {
		if !numericID.MatchString(uid) {
			return errors.New("expected a numeric similar UID")
		}
		if s.uids == nil {
			s.uids = make(map[string]bool)
		}
		s.uids[uid] = true
		return nil
	})
}

func (s similarFlags) config() (*similarRelay, error) {
	if s.root == "" && len(s.uids) == 0 {
		return nil, nil
	}
	if !filepath.IsAbs(s.root) || filepath.Clean(s.root) != s.root || s.root == "/" || len(s.uids) == 0 {
		return nil, errors.New("similar requires a clean absolute --index-root and at least one --index-uid")
	}
	dir, err := openSimilarRoot(s.root)
	if err != nil {
		return nil, fmt.Errorf("cannot open private --index-root: %w", err)
	}
	dir.Close()
	return &similarRelay{root: s.root, uids: s.uids, active: make(chan struct{}, 1)}, nil
}

func (s *similarRelay) authorize(uid, path string) (string, string, error) {
	denied := status.Error(codes.PermissionDenied, "similar index is not authorized for this UID")
	if s == nil || !s.uids[uid] || filepath.Clean(path) != path {
		return "", "", denied
	}
	prefix := s.root + "/" + uid + "/" + similarKind
	leaf, ok := strings.CutPrefix(path, prefix+"/")
	if !ok || !indexName.MatchString(leaf) {
		return "", "", denied
	}
	return uid + "/" + similarKind, leaf, nil
}

func openSimilarRoot(root string) (*os.File, error) {
	fd, err := openResultDir(root)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		unix.Close(fd)
		return nil, errors.New("expected a private index root owned by the relay user")
	}
	return os.NewFile(uintptr(fd), "index-root"), nil
}

func openSimilarDir(root, parent string) (*os.File, error) {
	dir, err := openSimilarRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat2(int(dir.Fd()), parent, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "index-parent"), nil
}

// The leaf cannot be a link to a different account, including a hard link.
// Stat before opening so non-regular entries are rejected without opening them.
func openIndex(dir *os.File, leaf string) (*os.File, unix.Stat_t, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), leaf, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, unix.Stat_t{}, nil
		}
		return nil, st, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return nil, st, errors.New("index is not a singly linked regular file")
	}
	fd, err := unix.Openat2(int(dir.Fd()), leaf, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, st, err
	}
	var opened unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil || !sameIndex(st, opened) {
		unix.Close(fd)
		return nil, st, errors.New("index changed while opening")
	}
	return os.NewFile(uintptr(fd), "index"), opened, nil
}

func sameIndex(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Nlink == b.Nlink &&
		a.Size == b.Size && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}

func (s *similarRelay) receive(ctx context.Context, stream messageReceiver, dir *os.File, parent, leaf string, before unix.Stat_t) ([]byte, error) {
	out, err := snapshotFrame(stream)
	if err != nil {
		return nil, err
	}
	ok, err := similarSuccess(out)
	if err != nil {
		return nil, err
	}
	if !ok {
		return out, similarEnd(stream)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, status.Error(codes.Internal, "cannot name temporary similar index")
	}
	name := ".similar-" + hex.EncodeToString(nonce[:])
	created := false
	defer func() {
		if created {
			unix.Unlinkat(int(dir.Fd()), name, 0)
		}
	}()
	present, err := receiveSnapshot(stream, func() (*os.File, error) {
		fd, err := unix.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err != nil {
			return nil, err
		}
		created = true
		return os.NewFile(uintptr(fd), name), nil
	})
	if err != nil {
		return nil, err
	}
	if err := similarEnd(stream); err != nil {
		return nil, err
	}
	if !present {
		return nil, status.Error(codes.DataLoss, "similar index is missing from worker output")
	}
	if err := s.commit(ctx, dir, parent, leaf, name, before); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *similarRelay) commit(ctx context.Context, dir *os.File, parent, leaf, temp string, before unix.Stat_t) error {
	current, err := openSimilarDir(s.root, parent)
	changed := status.Error(codes.Aborted, "similar index or index directory changed during inference")
	if err != nil {
		return changed
	}
	defer current.Close()
	a, errA := dir.Stat()
	b, errB := current.Stat()
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return changed
	}
	var at unix.Stat_t
	fd := int(current.Fd())
	flags := uint(0)
	err = unix.Fstatat(fd, leaf, &at, unix.AT_SYMLINK_NOFOLLOW)
	if before.Nlink == 0 {
		if !errors.Is(err, unix.ENOENT) {
			return changed
		}
		flags = unix.RENAME_NOREPLACE
	} else if err != nil || !sameIndex(before, at) {
		return changed
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	if err := unix.Renameat2(int(dir.Fd()), temp, fd, leaf, flags); err != nil {
		return status.Error(codes.Internal, "cannot replace similar index")
	}
	if err := current.Sync(); err != nil {
		return status.Error(codes.Internal, "similar index replaced; directory sync failed")
	}
	return nil
}
