// Command filebrowsere2e serves the disposable plane for the file-browser end-to-end capstone's
// GUI leg: the fixture Ask/Project/Auth Connect services plus the SPA's HTTP auth routes.
//
//	go run ./internal/testfixtures/filebrowsere2e/cmd/filebrowsere2e \
//	  -addr 127.0.0.1:18081 -main-dir <fixture dir> -broken-dir <missing dir>
//
// It is a TEST-ONLY artifact by location (internal/testfixtures/, not cmd/), so it is never a
// shipped binary — `make cross-compile` builds only ./cmd/orchicon and ./cmd/orch.
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/beardedparrott/orchicon/internal/testfixtures/filebrowsere2e"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18081", "address to bind")
	mainDir := flag.String("main-dir", "", "project_dir for the main fixture project")
	brokenDir := flag.String("broken-dir", "", "project_dir for the 'broken' fixture project (a path that does not exist)")
	flag.Parse()

	if *mainDir == "" {
		log.Fatal("filebrowsere2e: -main-dir is required")
	}

	dirs := map[string]string{
		filebrowsere2e.MainID: *mainDir,
		// NoDirID is deliberately absent: the project exists with no project_dir, which is the
		// CodeFailedPrecondition state the SPA must render distinctly.
		filebrowsere2e.BrokenID: *brokenDir,
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           filebrowsere2e.Mux(dirs),
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("filebrowsere2e: listening on %s (main=%s)", *addr, *mainDir)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Printf("filebrowsere2e: serve: %v", err)
		os.Exit(1)
	}
}
