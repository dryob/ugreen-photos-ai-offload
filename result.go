package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openResultDir(path string) (int, error) {
	return unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
}

func publish(ctx context.Context, dir int, root, leaf string, data []byte) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temp := ".offload-" + hex.EncodeToString(nonce[:])
	fd, err := unix.Openat(dir, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dir, temp, 0)
	file := os.NewFile(uintptr(fd), temp)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// If the parent changed during inference, do not acknowledge an invisible write.
	current, err := openResultDir(root)
	if err != nil {
		return err
	}
	defer unix.Close(current)
	var a, b unix.Stat_t
	if err = unix.Fstat(dir, &a); err != nil {
		return err
	}
	if err = unix.Fstat(current, &b); err != nil {
		return err
	}
	if a.Dev != b.Dev || a.Ino != b.Ino {
		return errors.New("result directory changed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return unix.Renameat2(dir, temp, current, leaf, unix.RENAME_NOREPLACE)
}
