package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"golang.org/x/term"

	"pagehub/internal/app"
	"pagehub/internal/config"
	"pagehub/internal/domain"
)

var stdinLines = bufio.NewReader(os.Stdin)

// readPassword is replaced in tests. It reads from the terminal without echo,
// or one line from stdin when stdin is not a terminal (scripts).
var readPassword = func(prompt string, stderr io.Writer) (string, error) {
	fmt.Fprint(stderr, prompt)
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(stderr)
		return string(b), err
	}
	line, err := stdinLines.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func askNewPassword(stderr io.Writer) (string, error) {
	p1, err := readPassword("新密碼（8～64 字元）：", stderr)
	if err != nil {
		return "", err
	}
	p2, err := readPassword("再輸入一次：", stderr)
	if err != nil {
		return "", err
	}
	if p1 != p2 {
		return "", errors.New("兩次輸入的密碼不一致")
	}
	return p1, nil
}

const adminUsage = `usage:
  pagehub admin create <username> [--display-name NAME] [--data-dir DIR]
  pagehub admin set-password <username> [--data-dir DIR]
`

func runAdmin(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprint(stderr, adminUsage)
		return 2
	}
	sub, username := args[0], args[1]
	fs := flag.NewFlagSet("admin", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDir := fs.String("data-dir", config.DefaultDataDir(runtime.GOOS), "data directory")
	display := fs.String("display-name", "", "display name (default: username)")
	if err := fs.Parse(args[2:]); err != nil || fs.NArg() > 0 || strings.HasPrefix(username, "-") {
		fmt.Fprint(stderr, adminUsage)
		return 2
	}
	if *dataDir == "" {
		fmt.Fprintf(stderr, "pagehub: --data-dir is required on this OS\n")
		return 2
	}
	ctx := context.Background()
	var err error
	switch sub {
	case "create":
		if *display == "" {
			*display = username
		}
		var pw string
		if pw, err = askNewPassword(stderr); err == nil {
			err = app.CreateAdmin(ctx, *dataDir, username, *display, pw)
		}
		if err == nil {
			fmt.Fprintf(stdout, "已建立管理者 %s。\n", username)
		}
	case "set-password":
		var pw string
		if pw, err = askNewPassword(stderr); err == nil {
			err = app.SetPassword(ctx, *dataDir, username, pw)
		}
		if err == nil {
			fmt.Fprintf(stdout, "已更新 %s 的密碼，並登出其所有工作階段與 token。\n", username)
		}
	default:
		fmt.Fprint(stderr, adminUsage)
		return 2
	}
	if err != nil {
		var ae *domain.AppError
		if errors.As(err, &ae) {
			fmt.Fprintf(stderr, "pagehub: %s\n", ae.Message)
		} else {
			fmt.Fprintf(stderr, "pagehub: %v\n", err)
		}
		return 1
	}
	return 0
}
