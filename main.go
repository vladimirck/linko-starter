package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"boot.dev/linko/internal/linkoerr"
	"boot.dev/linko/internal/store"
	pkgerr "github.com/pkg/errors"
)

type closeFunc func() error

type stackTracer interface {
	error
	StackTrace() pkgerr.StackTrace
}

type multiError interface {
	error
	Unwrap() []error
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	httpPort := flag.Int("port", 8899, "port to listen on")
	dataDir := flag.String("data", "./data", "directory to store data")
	flag.Parse()

	status := run(ctx, cancel, *httpPort, *dataDir)
	cancel()
	os.Exit(status)
}

func run(ctx context.Context, cancel context.CancelFunc, httpPort int, dataDir string) int {
	logger, closeFunction, err := initializeLogger();
	if err != nil{
		fmt.Fprintf(os.Stderr, "Error while creating the logger: %s", err)
		return 1
	}

	defer func() {
			err := closeFunction()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error deinitializing the logger: %s", err)
			}
			return
		}()

	st, err := store.New(dataDir, logger)
	if err != nil {
		logger.Error(fmt.Sprintf("failed to create store: %v", err))
		return 1
	}
	s := newServer(*st, httpPort, cancel, logger)
	var serverErr error
	go func() {
		serverErr = s.start()
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	logger.Debug("Linko is shutting down")
	defer cancel()

	if err := s.shutdown(shutdownCtx); err != nil {
		logger.Error(fmt.Sprintf("failed to shutdown server: %v", err))
		return 1
	}
	if serverErr != nil {
		logger.Error(fmt.Sprintf("server error: %v", serverErr))
		return 1
	}
	return 0
}

func initializeLogger() (*slog.Logger, closeFunc,error) {
	value, ok := os.LookupEnv("LINKO_LOG_FILE")
	closeFunction := func() error {
		return nil
	}

	stderrHandler := slog.NewTextHandler(os.Stderr,
		&slog.HandlerOptions{
			Level: slog.LevelDebug,
			ReplaceAttr: replaceAttr,
		})

	if ok {
		file, err := os.OpenFile(value, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	    if err != nil{
	    	return nil, closeFunction, fmt.Errorf("Error creating the file %s: %s", value, err)
	    }
		bufFile := bufio.NewWriterSize(file, 8192)
		fileHandler := slog.NewJSONHandler(bufFile,
			&slog.HandlerOptions{Level: slog.LevelInfo,
				ReplaceAttr: replaceAttr,
			})
		closeFunction = func() error {
			err := bufFile.Flush()
			if err != nil {
				return fmt.Errorf("Logger buffer cannot be flushed: %s", err)
			}
			err = file.Close()
			if err != nil {
				return fmt.Errorf("Logger file cannot be closed: %s", err)
			}
			return nil
		}

		return slog.New(slog.NewMultiHandler(stderrHandler, fileHandler)), closeFunction, nil
	}


	return slog.New(stderrHandler), closeFunction, nil
}

func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	if a.Key == "error" {
		err, ok := a.Value.Any().(error)
		if !ok {
			return a
		}

		// if multiErrs, ok := errors.AsType[multiError](err); ok {
		// 	errorArray = multiErrs.Unwrap()
		if multiErrs, ok := errors.AsType[multiError](err); ok {
			errs := multiErrs.Unwrap()
			var attrs []slog.Attr
			for i, e := range errs {
				attrs = append(attrs, slog.GroupAttrs(fmt.Sprintf("error_%d", i+1), linkoerr.Attrs(e)...))
			}
			return slog.GroupAttrs("errors", attrs...)
		}

		return slog.GroupAttrs("error", linkoerr.Attrs(err)...)

		// if _, ok := errors.AsType[stackTracer](err); ok {

		// 	return slog.GroupAttrs("error", slog.Attr{
		// 		Key:   "message",
		// 		Value: slog.StringValue(stackErr.Error()),
		// 	}, slog.Attr{
		// 		Key:   "stack_trace",
		// 		Value: slog.StringValue(fmt.Sprintf("%+v", stackErr.StackTrace())),
		// 	})
		// }
		// return slog.String("error", fmt.Sprintf("%+v", err))
	}
	return a
}
