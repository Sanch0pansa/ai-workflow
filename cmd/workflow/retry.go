package main

import (
	"errors"
	"flag"

	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/infra/runstore"
)

func retryGateChecks(args []string) error {
	flags := flag.NewFlagSet("retry-gates", flag.ContinueOnError)
	dir := flags.String("state-dir", "", "directory containing workflow state")
	stage := flags.String("stage", "", "stage ID with an open gate wave")
	var gates []identity.GateID
	flags.Func("gate", "gate ID to retry; repeat for each gate", func(value string) error { gates = append(gates, identity.GateID(value)); return nil })
	if err := flags.Parse(args); err != nil {
		return commandParseError(err)
	}
	if *dir == "" || *stage == "" || len(gates) == 0 || flags.NArg() != 0 {
		return errors.New("retry-gates requires -state-dir, -stage and at least one -gate")
	}
	store, err := runstore.OpenLocalFileRunStore(*dir)
	if err != nil {
		return err
	}
	workflowID, runID := store.IDs()
	return app.RetryGateChecks(store, store, workflowID, runID, identity.StageID(*stage), gates)
}
