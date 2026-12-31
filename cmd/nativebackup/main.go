// etech-backup is a separate, local-only service. It is never invoked by the web API.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"servergate/internal/nativebackup"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := nativebackup.Load()
	if err == nil {
		err = nativebackup.Run(ctx, c)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Native database backup completed. Verify restoration on a disposable test database.")
}
