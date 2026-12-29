package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"

	"github.com/prashanth/vishwakarma/internal/schema"
	"github.com/prashanth/vishwakarma/internal/server"
	"github.com/prashanth/vishwakarma/internal/tfcheck"
	"github.com/prashanth/vishwakarma/internal/ui"
)

const defaultPort = 7420

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	port := fs.Int("port", 0, fmt.Sprintf("port to listen on (default %d, or any free one if it is taken)", defaultPort))
	dir := fs.String("dir", "", "directory the .tf files live in (default: the graph document's directory)")
	noOpen := fs.Bool("no-open", false, "do not open a browser")
	positional, err := parseWithPositionals(fs, args)
	if err != nil {
		return err
	}
	project := defaultProject
	switch len(positional) {
	case 0:
	case 1:
		project = positional[0]
	default:
		return fmt.Errorf("serve: only one graph document can be opened at a time")
	}
	if project, err = filepath.Abs(project); err != nil {
		return err
	}
	if *dir == "" {
		*dir = filepath.Dir(project)
	}
	if *dir, err = filepath.Abs(*dir); err != nil {
		return err
	}
	for _, d := range []string{filepath.Dir(project), *dir} {
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			return fmt.Errorf("serve: %s is not a directory", d)
		}
	}

	cache, err := schema.NewCache("")
	if err != nil {
		return err
	}
	checkDir, err := tfcheck.DefaultDir()
	if err != nil {
		return err
	}
	cfg := server.Config{Version: version, ProjectPath: project, Dir: *dir, Cache: cache, CheckDir: checkDir}
	if files, ok := ui.Files(); ok {
		cfg.UI = files
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Without terraform the canvas still opens, but has no schemas to offer.
	if _, err := ensureTerraform(ctx, os.Stdout); ctx.Err() != nil {
		return nil
	} else if err != nil {
		fmt.Fprintf(os.Stderr, "note: %v\nProvider schemas and checks need Terraform. Try again with: vishwakarma setup\n", err)
	}

	listener, err := listen(*port)
	if err != nil {
		return err
	}

	url := "http://" + listener.Addr().String()
	fmt.Printf("Vishwakarma is running at %s\n  project: %s\n  files:   %s\nPress Ctrl+C to stop.\n", url, project, *dir)
	if cfg.UI == nil {
		fmt.Fprintln(os.Stderr, "note: this build has no canvas; run `npm ci && npm run build` in web/ and build again")
	} else if !*noOpen {
		if err := openBrowser(url); err != nil {
			fmt.Fprintf(os.Stderr, "note: could not open a browser: %v\n", err)
		}
	}
	if err := server.Serve(ctx, listener, server.New(cfg)); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// listen only ever binds the loopback address: the server has no accounts, so
// it must not be reachable from other machines.
func listen(port int) (net.Listener, error) {
	addr := func(p int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(p)) }
	if port != 0 {
		return net.Listen("tcp", addr(port))
	}
	if l, err := net.Listen("tcp", addr(defaultPort)); err == nil {
		return l, nil
	}
	return net.Listen("tcp", addr(0))
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
