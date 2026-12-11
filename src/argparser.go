package src

import (
	"flag"
	"io"
	"os"
)

type ParsedArgs struct {
	Text      *string
	Port      *int
	Filenames []string
}

func ArgparserParse() *ParsedArgs {
	stdinMode := flag.Bool("stdin", false, "text to send to clients. Panics when used with --text")
	r := ParsedArgs{
		flag.String("text", "", "text to send to clients. Panics when used with --stdin"),
		flag.Int("port", 8000, "port to listen on"),
		flag.Args(),
	}
	flag.Parse()
	if *r.Text != "" && *stdinMode {
		panic("cannot use --text and --stdin simultaneously")
	}
	if *stdinMode {
		stdinText, err := io.ReadAll(os.Stdin)
		if err != nil {
			panic(err)
		}
		*r.Text = string(stdinText)
	}
	return &r
}
