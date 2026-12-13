// Command handlercheck runs kei-kun's own static checks, go/analysis passes over the module
// that golangci-lint has no linter for, as a go vet tool. Each pass is one entry of analyzers,
// so a later check is one more line there:
//
//   - handlercheck (internal/handlercheck): event handlers and chain steps never wait on
//     Discord, outbound HTTP, a channel or a sleep (ADR 0014 §1, §2).
//
// make lint builds it into bin/ and runs it as
//
//	go vet -vettool=$PWD/bin/handlercheck ./...
//
// go vet prints each finding with its position and fails on any.
package main

import (
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/unitchecker"

	"github.com/hazptr/kei-kun/internal/handlercheck"
)

const module = "github.com/hazptr/kei-kun"

func main() {
	unitchecker.Main(analyzers()...)
}

// analyzers are the passes the command runs.
func analyzers() []*analysis.Analyzer {
	return []*analysis.Analyzer{handlercheck.New(handlerConfig())}
}

// handlerConfig is the handler check's view of the module (ADR 0014 §2).
func handlerConfig() handlercheck.Config {
	return handlercheck.Config{
		Module: module,
		Core:   module + "/internal/core",
		// Enqueue runs a dropped item's Drop on the handler's goroutine.
		RootFields: []string{module + "/internal/actionq.Item.Drop"},
		// The queues' Enqueue methods: function values given to them are queued work.
		Enqueue: []string{
			"(*" + module + "/internal/actionq.Queue).Enqueue",
			"(*" + module + "/internal/logpost.Poster).Enqueue",
			"(*" + module + "/internal/logpost.Poster).EnqueueEdit",
		},
		// Waiting for queued work to finish.
		Blocking: []string{"(*" + module + "/internal/actionq.Queue).Drain"},
		Allow:    handlerAllow(),
	}
}

// handlerAllow lists the blocking calls handlers may reach, each with its ADR. Empty since ADR
// 0014 G2; an entry needs its own gate, like the seam test's discordtest.Allow.
func handlerAllow() []handlercheck.Allowed {
	return nil
}
