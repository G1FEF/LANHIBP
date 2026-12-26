package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
)

func printHelp(flags *flag.FlagSet, out io.Writer) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "lanhibp %s\n\nUsage: lanhibp [command] [options]\nWithout a command, start the HTTPS service and database scheduler.\n", version)
	for _, group := range []string{"Commands", "Options"} {
		fmt.Fprintf(&buf, "\n%s:\n", group)
		flags.VisitAll(func(f *flag.Flag) {
			if f.Name == "h" {
				return
			}
			arg, description := flag.UnquoteUsage(f)
			if (group == "Commands") != (arg == "") {
				return
			}
			name := "--" + f.Name
			if f.Name == "help" {
				name = "-h, " + name
			}
			if arg != "" {
				name += " " + arg
			}
			fmt.Fprintf(&buf, "  %-20s %s\n", name, description)
			if arg != "" {
				fmt.Fprintf(&buf, "  %-20s Default: %s\n", "", f.DefValue)
			}
		})
	}
	fmt.Fprintln(&buf, "\nUse --status and --update as root or the lanhibp service user.")
	fmt.Fprintln(&buf, "For a custom data directory, pass the same --data path to --status, --update and --upgrade.")
	_, err := buf.WriteTo(out)
	return err
}
