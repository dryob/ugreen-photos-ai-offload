// Command photos-offload relays inference to an operator-owned CPU worker.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const stockService = "aiconsole.InferServerService"
const stockSocket = "/run/ugreen/grpc/com.ugreen.aiconsole.itm_image_ai_sdk_server.sock"
const bridgeService = "photosoffload.Image"
const maxEnvelope = 256 << 20 // Match the working relay's result-message allowance.
const defaultListen = "127.0.0.1:18430"

type mediaRoot struct{ prefix, resolved string }
type rootList []mediaRoot

func (r *rootList) String() string {
	var paths []string
	for _, root := range *r {
		paths = append(paths, root.prefix)
	}
	return strings.Join(paths, ",")
}
func (r *rootList) Set(s string) error {
	if !filepath.IsAbs(s) || filepath.Clean(s) != s || s == "/" {
		return errors.New("expected an absolute, clean media directory other than /")
	}
	resolved, err := filepath.EvalSymlinks(s)
	if err != nil {
		return err
	}
	if resolved == "/" {
		return errors.New("media root resolves to /")
	}
	*r = append(*r, mediaRoot{prefix: s, resolved: resolved})
	return nil
}

func client(target string, dialer func(context.Context, string) (net.Conn, error)) (*grpc.ClientConn, error) {
	return grpc.NewClient("passthrough:///"+target,
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(dialer),
		grpc.WithDisableRetry(), grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{}),
			grpc.MaxCallSendMsgSize(maxEnvelope), grpc.MaxCallRecvMsgSize(maxEnvelope)))
}

func dial(network string) func(context.Context, string) (net.Conn, error) {
	return func(ctx context.Context, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, "Usage: photos-offload <relay|backend|probe> [flags]; use <command> --help for details")
		return nil
	}
	if args[0] == "probe" {
		return probe(args[1:])
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	server := grpc.NewServer(grpc.ForceServerCodec(rawCodec{}), grpc.MaxRecvMsgSize(maxEnvelope), grpc.MaxSendMsgSize(maxEnvelope))
	var listener net.Listener
	switch args[0] {
	case "relay":
		name := flags.String("worker", string(imageWorker), "worker: "+workerChoices)
		socketFlag := flags.String("socket", "", "local Photos Unix socket (ITM Image has a default)")
		backend := flags.String("backend", "", "worker bridge host:port (or local SSH tunnel endpoint)")
		results := flags.String("result-root", "", "absolute existing Photos result directory (ITM Image only)")
		var roots rootList
		var similar similarFlags
		similar.bind(flags)
		flags.Var(&roots, "media-root", "absolute authorized input directory; repeat for multiple roots")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		w, err := selectWorker(*name)
		if err != nil {
			return err
		}
		socket, err := w.endpoint(*socketFlag)
		if err != nil {
			return err
		}
		if _, port, err := net.SplitHostPort(*backend); err != nil || port == "" || !filepath.IsAbs(socket) || flags.NArg() != 0 {
			return errors.New("set --backend host:port and use an absolute --socket")
		}
		if w.hasMedia() && len(roots) == 0 {
			return errors.New("image workers require at least one --media-root")
		}
		if w == imageWorker && (!filepath.IsAbs(*results) || filepath.Clean(*results) != *results || *results == "/") {
			return errors.New("ITM Image requires an absolute, clean --result-root other than /")
		}
		if w != imageWorker && *results != "" {
			return errors.New("--result-root is only supported for ITM Image")
		}
		index, err := similar.config()
		if err != nil {
			return err
		}
		if (w == "similar_cluster") != (index != nil) {
			return errors.New("similar_cluster requires --index-root and --index-uid; other workers do not use them")
		}
		conn, err := client(*backend, dial("tcp"))
		if err != nil {
			return err
		}
		defer conn.Close()
		r := relay{backend: conn, worker: w, roots: roots, results: *results}
		if index == nil {
			r.register(server)
		} else {
			call := func(ctx context.Context, msg []byte) ([]byte, error) { return index.execute(ctx, r, msg) }
			register(server, stockService, []grpc.MethodDesc{unary(stockService, "Ping", r.ping), unary(stockService, "Execute", call)}, nil)
		}
		local, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
		if err != nil {
			return fmt.Errorf("listen on Photos socket (will not unlink an existing socket): %w", err)
		}
		defer local.Close()
		if err := os.Chmod(socket, 0660); err != nil {
			return err
		}
		listener = local
	case "backend":
		name := flags.String("worker", string(imageWorker), "worker: "+workerChoices)
		bind := flags.String("listen", "", "bridge host:port (ITM Image defaults to "+defaultListen+")")
		socketFlag := flags.String("sdk-socket", "", "local stock worker Unix socket (ITM Image has a default)")
		stage := flags.String("stage", "", "existing private staging directory for image workers")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		w, err := selectWorker(*name)
		if err != nil {
			return err
		}
		socket, err := w.endpoint(*socketFlag)
		if err != nil {
			return err
		}
		if *bind == "" && w == imageWorker {
			*bind = defaultListen
		}
		if _, port, err := net.SplitHostPort(*bind); w != imageWorker && (err != nil || port == "" || port == "0") {
			return errors.New("non-default workers require an explicit --listen host:port")
		}
		if !filepath.IsAbs(socket) || flags.NArg() != 0 {
			return errors.New("use an absolute --sdk-socket")
		}
		if w.hasMedia() {
			if !filepath.IsAbs(*stage) {
				return errors.New("image workers require an absolute --stage")
			}
			st, err := os.Stat(*stage)
			if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
				return errors.New("--stage must be an existing private directory (0700)")
			}
		}
		conn, err := client(socket, dial("unix"))
		if err != nil {
			return err
		}
		defer conn.Close()
		b := bridge{sdk: conn, worker: w, stage: *stage}
		if w == "similar_cluster" {
			register(server, bridgeService, []grpc.MethodDesc{unary(bridgeService, "Ping", b.ping)}, []grpc.StreamDesc{similarBridge(b)})
		} else {
			b.register(server)
		}
		listener, err = net.Listen("tcp", *bind)
		if err != nil {
			return err
		}
		defer listener.Close()
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); server.GracefulStop() }()
	log.Printf("%s ready", args[0])
	return server.Serve(listener)
}

func main() {
	// The Unix socket's directory should also be restricted to trusted callers.
	syscall.Umask(0077)
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}
