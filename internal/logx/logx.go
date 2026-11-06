package logx

import (
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog"
)

type Logger struct {
	logger zerolog.Logger
}

var logger = newDefaultLogger()

type logSink struct {
	minLevel zerolog.Level
	writer   io.Writer
}

type levelWriter struct {
	sinks []logSink
}

func (w levelWriter) Write(p []byte) (int, error) {
	return w.WriteLevel(zerolog.InfoLevel, p)
}

func (w levelWriter) WriteLevel(level zerolog.Level, p []byte) (int, error) {
	var firstErr error
	for _, sink := range w.sinks {
		if level < sink.minLevel {
			continue
		}
		if _, err := sink.writer.Write(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return len(p), firstErr
}

func Init() error {
	dir := filepath.Join("logs", time.Now().Format("2006-01-02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	infoFile, err := openLogFile(filepath.Join(dir, "info.log"))
	if err != nil {
		return err
	}
	warnFile, err := openLogFile(filepath.Join(dir, "warning.log"))
	if err != nil {
		return err
	}
	errorFile, err := openLogFile(filepath.Join(dir, "error.log"))
	if err != nil {
		return err
	}
	fatalFile, err := openLogFile(filepath.Join(dir, "fatal.log"))
	if err != nil {
		return err
	}

	logger = &Logger{logger: zerolog.New(levelWriter{sinks: []logSink{
		{minLevel: zerolog.InfoLevel, writer: zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339, NoColor: true}},
		{minLevel: zerolog.InfoLevel, writer: zerolog.ConsoleWriter{Out: infoFile, TimeFormat: time.RFC3339, NoColor: true}},
		{minLevel: zerolog.WarnLevel, writer: zerolog.ConsoleWriter{Out: warnFile, TimeFormat: time.RFC3339, NoColor: true}},
		{minLevel: zerolog.ErrorLevel, writer: zerolog.ConsoleWriter{Out: errorFile, TimeFormat: time.RFC3339, NoColor: true}},
		{minLevel: zerolog.FatalLevel, writer: zerolog.ConsoleWriter{Out: fatalFile, TimeFormat: time.RFC3339, NoColor: true}},
	}}).With().Timestamp().Caller().Logger()}
	return nil
}

func openLogFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}

func newDefaultLogger() *Logger {
	writer := zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339, NoColor: true}
	return &Logger{logger: zerolog.New(writer).With().Timestamp().Caller().Logger()}
}

func (l *Logger) Infof(format string, args ...any) {
	l.logger.Info().Msgf(format, args...)
}

func (l *Logger) Warnf(format string, args ...any) {
	l.logger.Warn().Msgf(format, args...)
}

func (l *Logger) Errorf(format string, args ...any) {
	l.logger.Error().Msgf(format, args...)
}

func (l *Logger) Fatalf(format string, args ...any) {
	l.logger.Fatal().Msgf(format, args...)
}

func (l *Logger) Infow(message string, keyValues ...any) {
	addFields(l.logger.Info(), keyValues...).Msg(message)
}

func addFields(event *zerolog.Event, keyValues ...any) *zerolog.Event {
	for i := 0; i+1 < len(keyValues); i += 2 {
		key, ok := keyValues[i].(string)
		if !ok {
			key = "field"
		}
		event = event.Interface(key, keyValues[i+1])
	}
	if len(keyValues)%2 != 0 {
		event = event.Interface("field", keyValues[len(keyValues)-1])
	}
	return event
}

func L() *Logger {
	return logger
}
