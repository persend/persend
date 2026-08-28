package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"text/tabwriter"

	"github.com/google/uuid"

	"github.com/persend/persend/internal/store"
	"github.com/persend/persend/internal/worker"
)

func runDLQ(logger *slog.Logger, args []string) error {
	if len(args) < 1 {
		usage()
		os.Exit(2)
	}
	switch args[0] {
	case "list":
		return dlqList()
	case "redrive":
		return dlqRedrive(logger, args[1:])
	default:
		usage()
		os.Exit(2)
		return nil
	}
}

func dlqList() error {
	ctx := rootContext()
	st, err := store.New(ctx, databaseURL())
	if err != nil {
		return err
	}
	defer st.Close()

	items, err := st.ListExhausted(ctx)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Println("dead-letter queue is empty")
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "MESSAGE\tENDPOINT\tURL\tEVENT\tATTEMPTS\tLAST ERROR\tLAST ATTEMPT")
	for _, it := range items {
		lastErr := ""
		if it.LastError != nil {
			lastErr = *it.LastError
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
			it.MessageID, it.EndpointID, it.EndpointURL, it.EventType,
			it.AttemptNo, lastErr, it.AttemptedAt.Format("2006-01-02 15:04:05"))
	}
	return tw.Flush()
}

// dlqRedrive re-enqueues one exhausted delivery as a fresh retry cycle: a new
// River job whose attempt numbering restarts at 1 (ADR-0004 — redrive is a
// human decision to start over, not a continuation of the exhausted cycle).
func dlqRedrive(logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("dlq redrive", flag.ExitOnError)
	msgFlag := fs.String("message", "", "message uuid")
	epFlag := fs.String("endpoint", "", "endpoint uuid")
	if err := fs.Parse(args); err != nil {
		return err
	}

	msgID, err := uuid.Parse(*msgFlag)
	if err != nil {
		return fmt.Errorf("--message must be a uuid: %w", err)
	}
	epID, err := uuid.Parse(*epFlag)
	if err != nil {
		return fmt.Errorf("--endpoint must be a uuid: %w", err)
	}

	ctx := rootContext()
	st, err := store.New(ctx, databaseURL())
	if err != nil {
		return err
	}
	defer st.Close()

	if _, err := st.GetMessage(ctx, msgID); err != nil {
		return fmt.Errorf("message %s: %w", msgID, err)
	}
	if _, err := st.GetEndpoint(ctx, epID); err != nil {
		return fmt.Errorf("endpoint %s: %w", epID, err)
	}

	riverClient, err := worker.NewRiverClient(st.Pool, st, logger, worker.Config{InsertOnly: true})
	if err != nil {
		return err
	}
	if _, err := riverClient.Insert(ctx, worker.DeliveryArgs{MessageID: msgID, EndpointID: epID}, nil); err != nil {
		return fmt.Errorf("enqueue redrive: %w", err)
	}

	fmt.Printf("redrive enqueued: message %s → endpoint %s (fresh retry cycle)\n", msgID, epID)
	return nil
}
