// SPDX-License-Identifier: GPL-3.0-or-later

package logging_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/inful/base/logging"
)

func ExampleNew() {
	var buf bytes.Buffer

	logger, err := logging.New(&buf, "debug", "json")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	logger.Debug("the server started", slog.String("addr", ":8080"))

	// The time is the only part of the line that differs from run to run.
	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		fmt.Println("error:", err)
		return
	}
	delete(entry, "time")
	fmt.Println(entry["level"], entry["msg"], entry["addr"])
	// Output:
	// DEBUG the server started :8080
}

func ExampleSetup() {
	var buf bytes.Buffer

	// Setup is the only function that changes global state, so the
	// previous logger is put back afterwards.
	previous := slog.Default()
	defer slog.SetDefault(previous)

	logger, err := logging.Setup(&buf, "warn", "text")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println(logger == slog.Default())

	logger.Info("this one is below the level")
	fmt.Println(strings.Contains(buf.String(), "below the level"))
	// Output:
	// true
	// false
}

func ExampleParseFormat() {
	for _, s := range []string{"", "text", "json", "yaml"} {
		format, err := logging.ParseFormat(s)
		if err != nil {
			fmt.Printf("%q -> error\n", s)
			continue
		}
		fmt.Printf("%q -> %q\n", s, format)
	}
	// Output:
	// "" -> "text"
	// "text" -> "text"
	// "json" -> "json"
	// "yaml" -> error
}

func ExampleParseLevel() {
	for _, s := range []string{"", "debug", "warn", "warning", "loud"} {
		level, err := logging.ParseLevel(s)
		if err != nil {
			fmt.Printf("%q -> error\n", s)
			continue
		}
		fmt.Printf("%q -> %q\n", s, level)
	}
	// Output:
	// "" -> "info"
	// "debug" -> "debug"
	// "warn" -> "warn"
	// "warning" -> "warn"
	// "loud" -> error
}

func ExampleError() {
	fmt.Println(logging.Error(nil))
	fmt.Println(logging.Error(errors.New("the door is locked")))
	// Output:
	// error=
	// error=the door is locked
}

func ExampleRedactURL() {
	fmt.Println(logging.RedactURL("https://user:token@example.com/repo.git"))
	fmt.Println(logging.RedactURL("https://example.com/repo.git"))
	// Output:
	// https://example.com/repo.git
	// https://example.com/repo.git
}
