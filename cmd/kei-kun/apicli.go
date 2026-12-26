package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/hazptr/kei-kun/internal/apicli"
	"github.com/hazptr/kei-kun/internal/clisock"
)

// builtins are the commands of the binary itself; every other one is the running bot's (internal/apicli).
func builtins() []string {
	return []string{
		"access check", "bind", "healthcheck", "invite", "levels import-amari", "levels resync", "settings", "tags import", "unbind",
	}
}

// apiCommand runs a command of the dashboard's API on the running bot (ADR 0043 §8), on the socket get's
// environment names.
func apiCommand(ctx context.Context, args []string, get func(string) string, in io.Reader, out, errOut io.Writer) int {
	r := &envReader{get: get}
	socket := r.cliSocket()
	if err := errors.Join(r.errs...); err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun: config: %v\n", err) // the exit status is the result
		return exitFailed
	}
	return apicli.Run(ctx, args, botOn(socket), builtins(), in, out, errOut)
}

// botOn is the bot on socket.
func botOn(socket string) apicli.Bot {
	return apicli.Bot{Client: clisock.Client(socket, apicli.Limit)}
}
