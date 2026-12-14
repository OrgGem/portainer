// The log storage companion runs in the managed collector's network
// namespace. It has no Portainer connection and no Docker socket.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/portainer/portainer/api/stacks/logexport"
)

func main() {
	environment := flag.Int("environment", 0, "required environment ID from the collector")
	manage := flag.Bool("manage-retention", false, "allow the collector to preview and save retention days")
	remove := flag.Bool("apply-retention", false, "delete expired continuous export files after each scan")
	flag.Parse()
	raw, err := os.ReadFile("/etc/portainer/storage.json")
	if err != nil {
		log.Fatal(err)
	}
	worker, err := logexport.OpenStorageWorker("/exports", raw, *remove)
	if err != nil {
		log.Fatal(err)
	}
	defer worker.Close()
	if *environment != int(worker.EnvironmentID()) {
		log.Fatal("Storage policy must match collector environment")
	}
	if *manage {
		worker.EnableRetentionManagement()
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	worker.Sweep(ctx, time.Now())
	server := &http.Server{Addr: logexport.WorkerAddress, Handler: worker, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = server.Shutdown(shutdownCtx)
				cancel()
				return
			case now := <-ticker.C:
				worker.Sweep(ctx, now)
			}
		}
	}()
	log.Printf("Loopback storage worker ready. Automatic expiration enabled=%t", *remove)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-done
}
