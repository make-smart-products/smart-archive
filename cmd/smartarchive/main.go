package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/make-smart-products/smart-archive/internal/zipengine"
)

const usage = "Smart Archive 0.3.0 (ZIP, Windows x64)\n  smartarchive create <source-file-or-directory> <new.zip>\n  smartarchive list <archive.zip>\n  smartarchive test <archive.zip>\n  smartarchive extract <archive.zip> <new-directory>\n"

func run(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, usage)
		return 0
	}
	var err error
	switch {
	case len(args) == 2 && args[0] == "list":
		var es []zipengine.Entry
		es, err = zipengine.List(ctx, args[1])
		if err == nil {
			for _, e := range es {
				typ := "FILE"
				if e.Directory {
					typ = "DIR"
				}
				if _, err = fmt.Fprintf(out, "%s\t%d\t%s\n", typ, e.Bytes, e.Name); err != nil {
					break
				}
			}
			if err == nil {
				return 0
			}
		}
	case len(args) == 2 && args[0] == "test":
		err = zipengine.Test(ctx, args[1])
	case len(args) == 3 && args[0] == "extract":
		err = zipengine.Extract(ctx, args[1], args[2])
	case len(args) == 3 && args[0] == "create":
		err = zipengine.Create(ctx, args[1], args[2])
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "Smart Archive:", err)
		return 1
	}
	fmt.Fprintln(out, "OK")
	return 0
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
