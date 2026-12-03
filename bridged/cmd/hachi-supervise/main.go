// hachi-supervise is a HACHI cloud container's process manager (internal/supervise): `j-inbox hosted run`
// replaces itself with it (execve, same pid) once the data key, the directories and hachi-bridged's bearer
// are ready. Its own binary, not a hachi-bridged subcommand: hachi-bridged's libraries (protobuf
// registries, the networks' tables) cost several MB at init even when unused; this imports none of them.
//
// Exit 143/130 after SIGTERM/SIGINT, 1 when every child keeps failing or the spec is wrong.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/supervise"
)

func main() { os.Exit(run()) }

func run() int {
	spec, err := supervise.ParseSpec(os.Getenv(supervise.SpecEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, "hachi-supervise:", err)
		return 1
	}
	// It holds almost nothing: keep the heap small.
	debug.SetGCPercent(50)
	s := supervise.New(spec, supervise.Defaults())
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	got := make(chan os.Signal, 1)
	go func() {
		sig := <-sigs
		got <- sig
		fmt.Printf("%s supervisor: stopping (%s)\n", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), sig)
		s.Stop()
	}()
	code := s.Run()
	select {
	case sig := <-got:
		if sig == syscall.SIGINT {
			return 130
		}
		return 143
	default:
		return code
	}
}
