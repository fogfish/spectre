// Command spectre serves the audio spectrogram analysis tool.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/fogfish/spectre/internal/birds"
	"github.com/fogfish/spectre/internal/media"
	"github.com/fogfish/spectre/internal/server"
	"github.com/fogfish/spectre/web"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "spectre:", err)
		os.Exit(1)
	}
}

func run() error {
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	addr := flag.String("addr", "127.0.0.1:7373", "address to listen on")
	data := flag.String("data", filepath.Join(cache, "spectre"), "directory for tracks and helper programs")
	dev := flag.String("dev", "", "serve the web interface from this directory instead of the embedded copy")
	noOpen := flag.Bool("no-open", false, "do not open the browser")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), "Usage:\n  spectre [flags]        start the tool\n  spectre [flags] setup  install yt-dlp, required for YouTube\n  spectre [flags] setup birds\n                         install BirdNET, required to find birds (about 500 MB)\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch flag.Arg(0) {
	case "":
	case "setup":
		switch flag.Arg(1) {
		case "":
		case "birds":
			err := birds.Install(ctx, filepath.Join(*data, "bin"), func(s string) { fmt.Println(s) })
			if err == nil {
				fmt.Println("installed BirdNET")
			}
			return err
		default:
			return fmt.Errorf("unknown setup %q", flag.Arg(1))
		}
		path, err := media.InstallYTDLP(ctx, filepath.Join(*data, "bin"))
		if err == nil {
			fmt.Println("installed", path)
		}
		return err
	default:
		return fmt.Errorf("unknown command %q", flag.Arg(0))
	}

	store, err := server.NewStore(ctx, *data)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(*addr)
	ip := net.ParseIP(host)
	remote := host != "localhost" && (ip == nil || !ip.IsLoopback())
	if remote {
		slog.Warn("spectre has no authentication and is reachable from the network", "addr", *addr)
	}
	var static fs.FS = web.Static()
	if *dev != "" {
		static = os.DirFS(*dev)
	}
	srv := &http.Server{Handler: server.New(store, static, remote), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
		_ = srv.Close()
	}()

	url := "http://" + ln.Addr().String()
	fmt.Println("spectre is running at", url)
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			fmt.Println("warning:", tool, "is not found, audio can not be imported (brew install ffmpeg)")
		}
	}
	if media.YTDLP(store.BinDir()) == "" {
		fmt.Println("note: YouTube import is off, run `spectre setup` to enable it")
	}
	if !*noOpen {
		open(url)
	}
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	store.Wait()
	return nil
}

func open(url string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", url).Start()
	case "linux":
		_ = exec.Command("xdg-open", url).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
}
