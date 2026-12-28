package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
)

type logLevel uint8

const (
	logNone logLevel = iota
	logError
	logWarn
	logInfo
	logDebug
)

var logLevelNames = [...]string{"none", "error", "warn", "info", "debug"}

func (l *logLevel) UnmarshalJSON(data []byte) error {
	var name string
	if json.Unmarshal(data, &name) == nil {
		for level, value := range logLevelNames {
			if name == value {
				*l = logLevel(level)
				return nil
			}
		}
	}
	return errors.New("log_level must be none, error, warn, info or debug")
}

type journalLog struct {
	level                  logLevel
	err, warn, info, debug *log.Logger
}

func (j journalLog) startup() {
	j.info.Printf("lanhibp starting version=%s log_level=%s", version, logLevelNames[j.level])
}

func newJournal(out io.Writer, level logLevel, systemd bool) journalLog {
	logger := func(severity logLevel, priority, label string) *log.Logger {
		if severity > level {
			return log.New(io.Discard, "", 0)
		}
		// systemd consumes the syslog priority at the start of a stream line.
		if systemd {
			return log.New(out, priority, 0)
		}
		return log.New(out, label+" ", log.LstdFlags)
	}
	return journalLog{
		level: level,
		err:   logger(logError, "<3>", "ERROR"),
		warn:  logger(logWarn, "<4>", "WARN"),
		info:  logger(logInfo, "<6>", "INFO"),
		debug: logger(logDebug, "<7>", "DEBUG"),
	}
}

// Configured once at startup, before listeners and workers start.
var journal = newJournal(os.Stderr, logInfo, os.Getenv("JOURNAL_STREAM") != "")

func configureJournal(level logLevel) {
	journal = newJournal(os.Stderr, level, os.Getenv("JOURNAL_STREAM") != "")
	// Include net/http diagnostics and other standard-library log output.
	log.SetOutput(journal.err.Writer())
	log.SetFlags(journal.err.Flags())
	log.SetPrefix(journal.err.Prefix())
}
