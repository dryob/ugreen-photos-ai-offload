// Command photos-offload relays ITM image inference to an operator-owned CPU worker.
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
		socket := flags.String("socket", stockSocket, "local Photos Unix socket")
		backend := flags.String("backend", "", "worker bridge host:port (or local SSH tunnel endpoint)")
		results := flags.String("result-root", "", "absolute existing Photos result directory")
		var roots rootList
		flags.Var(&roots, "media-root", "absolute authorized input directory; repeat for multiple roots")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if _, _, err := net.SplitHostPort(*backend); err != nil || !filepath.IsAbs(*results) || filepath.Clean(*results) != *results || *results == "/" || len(roots) == 0 || !filepath.IsAbs(*socket) || flags.NArg() != 0 {
			return errors.New("set --backend host:port, --result-root and at least one --media-root; use an absolute --socket")
		}
		conn, err := client(*backend, dial("tcp"))
		if err != nil {
			return err
		}
		defer conn.Close()
		r := relay{backend: conn, roots: roots, results: *results}
		register(server, stockService, []grpc.MethodDesc{unary(stockService, "Ping", r.ping), unary(stockService, "Execute", r.execute)}, nil)
		local, err := net.ListenUnix("unix", &net.UnixAddr{Name: *socket, Net: "unix"})
		if err != nil {
			return fmt.Errorf("listen on Photos socket (will not unlink an existing socket): %w", err)
		}
		defer local.Close()
		if err := os.Chmod(*socket, 0660); err != nil {
			return err
		}
		listener = local
	case "backend":
		bind := flags.String("listen", "127.0.0.1:18430", "bridge listen address (use an SSH tunnel or a restricted trusted LAN)")
		socket := flags.String("sdk-socket", stockSocket, "local stock ITM worker Unix socket")
		stage := flags.String("stage", "", "existing private staging directory on the worker")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if !filepath.IsAbs(*stage) || !filepath.IsAbs(*socket) || flags.NArg() != 0 {
			return errors.New("set an absolute --stage and --sdk-socket")
		}
		st, err := os.Stat(*stage)
		if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
			return errors.New("--stage must be an existing private directory (0700)")
		}
		conn, err := client(*socket, dial("unix"))
		if err != nil {
			return err
		}
		defer conn.Close()
		b := bridge{sdk: conn, stage: *stage}
		register(server, bridgeService, []grpc.MethodDesc{unary(bridgeService, "Ping", b.ping)}, []grpc.StreamDesc{{StreamName: "Execute", ClientStreams: true, Handler: b.execute}})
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
