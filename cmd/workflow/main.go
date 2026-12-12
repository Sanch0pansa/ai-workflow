package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/app"
	"ai-workflow/internal/app/agentstage"
	gateagent "ai-workflow/internal/app/gates/agent"
	"ai-workflow/internal/app/gates/command"
	gatehuman "ai-workflow/internal/app/gates/human"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
	"ai-workflow/internal/human"
	"ai-workflow/internal/infra/agent/codex"
	"ai-workflow/internal/infra/gatecommand"
	humanadapter "ai-workflow/internal/infra/gatehuman"
	"ai-workflow/internal/infra/gatereview"
	"ai-workflow/internal/infra/idgen"
	"ai-workflow/internal/infra/runstore"
	"ai-workflow/internal/infra/sessionstore"
	workspacepkg "ai-workflow/internal/infra/workspace"

	"gopkg.in/yaml.v3"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := dispatch(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: workflow <run|answer|retry-gates> [options]")
	}
	switch args[0] {
	case "run":
		return runWorkflow(ctx, args[1:])
	case "answer":
		return registerAnswer(ctx, args[1:])
	case "retry-gates":
		return retryGateChecks(args[1:])
	default:
		return fmt.Errorf("unknown command %q; use run, answer or retry-gates", args[0])
	}
}

func runWorkflow(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	dir := flags.String("state-dir", "", "directory containing workflow state")
	definition := flags.String("workflow", "", "workflow YAML for the first launch")
	binary := flags.String("codex", "codex", "Codex executable")
	wait := flags.Duration("wait", 30*time.Second, "live wait for a human answer before stopping")
	var inputs []string
	bindings := map[string]string{}
	flags.Func("binding", "workspace binding (name=path), repeat as needed", func(value string) error {
		name, path, ok := strings.Cut(value, "=")
		if !ok || name == "" || path == "" {
			return fmt.Errorf("invalid binding %q", value)
		}
		if _, exists := bindings[name]; exists {
			return fmt.Errorf("duplicate binding %q", name)
		}
		bindings[name] = path
		return nil
	})
	flags.Func("input", "input port and file (port=path), repeat for each port", func(value string) error {
		inputs = append(inputs, value)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return commandParseError(err)
	}
	if *dir == "" || flags.NArg() != 0 || *wait < 0 {
		return errors.New("run requires -state-dir, a nonnegative -wait and no positional arguments")
	}
	stateDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	store, err := runstore.OpenLocalFileRunStore(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		store, err = createRun(stateDir, *definition, inputs)
	}
	if err != nil {
		return err
	}

	workspace := &workspacepkg.LocalFileWorkspaceManager{Store: store, Bindings: bindings}
	executor := &agentstage.AgentStageExecutor{Sessions: &sessionstore.LocalFileSessionStoreFactory{Store: store}, Provider: codex.ProviderID, Client: codex.New(*binary), Answers: answerRepo(stateDir), Wait: *wait}
	gateExecutors := map[workflow.GateType]app.GateExecutor{
		workflow.GateTypeAgent: gateagent.Executor{Reviews: &gatereview.Sessions{Store: store, Client: codex.New(*binary), Provider: codex.ProviderID, Answers: answerRepo(stateDir), Wait: *wait}, Artifacts: workspacepkg.GateArtifactReader{}},
		workflow.GateTypeCmd:   command.Executor{Runner: gatecommand.Runner{}},
		workflow.GateTypeHuman: gatehuman.Executor{Questions: humanadapter.Questions{Store: store, Answers: answerRepo(stateDir)}, Artifacts: workspacepkg.GateArtifactReader{}, Wait: *wait},
	}
	service := app.NewExecuteCurrentStage(store, store, workspace, workspace, executor, gateExecutors)
	workflowID, runID := store.IDs()
	err = service.Execute(ctx, workflowID, runID)
	if !errors.Is(err, agent.ErrSessionPersistence) && !errors.Is(err, app.ErrGatePersistence) && (errors.Is(err, app.ErrStageWaiting) || errors.Is(err, app.ErrGateWaiting) || (ctx.Err() != nil && errors.Is(err, ctx.Err()))) {
		return nil
	}
	if errors.Is(err, app.ErrStageInterrupted) {
		return err
	}
	if err != nil {
		return errors.Join(err, store.MarkError(err))
	}
	return nil
}

func createRun(dir, filename string, inputFlags []string) (*runstore.LocalFileRunStore, error) {
	if filename == "" {
		return nil, errors.New("first launch requires -workflow")
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var w workflow.Workflow
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(&w); err != nil {
		return nil, fmt.Errorf("load workflow: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("expected one YAML workflow document")
	}
	w.AssignIDs()

	inputs := make(map[identity.PortName]artifact.Artifact, len(inputFlags))
	for _, input := range inputFlags {
		port, path, ok := strings.Cut(input, "=")
		if !ok || port == "" || path == "" {
			return nil, fmt.Errorf("invalid input %q; use port=path", input)
		}
		name := identity.PortName(port)
		spec, exists := w.Inputs[name]
		if !exists {
			return nil, fmt.Errorf("unknown input port %q", port)
		}
		if _, exists := inputs[name]; exists {
			return nil, fmt.Errorf("duplicate input port %q", port)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		inputs[name] = artifact.Artifact{
			ID: identity.ArtifactID(idgen.NewID()), ArtifactSpecID: spec, Content: string(data),
		}
	}
	r, err := run.NewWorkflowRun(identity.WorkflowRunID(idgen.NewID()), &w, inputs)
	if err != nil {
		return nil, err
	}
	return runstore.CreateLocalFileRunStore(dir, &w, r)
}

func registerAnswer(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("answer", flag.ContinueOnError)
	dir := flags.String("state-dir", "", "directory containing workflow state")
	id := flags.String("request-id", "", "question ID from state.json")
	text := flags.String("text", "", "answer text; human gate verdicts require JSON with decision and comment")
	if err := flags.Parse(args); err != nil {
		return commandParseError(err)
	}
	if *dir == "" || *id == "" || flags.NArg() != 0 {
		return errors.New("answer requires -state-dir and -request-id and accepts no positional arguments")
	}
	store, err := runstore.OpenLocalFileRunStore(*dir)
	if err != nil {
		return err
	}
	repo := answerRepo(*dir)
	if !store.IsOpenQuestion(*id) {
		_, exists, err := repo.Find(ctx, *id)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("question %q is not open", *id)
		}
	}
	if store.IsOpenGateQuestion(*id) {
		if _, err := humanadapter.ParseAnswer(*text); err != nil {
			return err
		}
	}
	return repo.Register(ctx, *id, human.Answer{Text: *text})
}

func answerRepo(dir string) human.FileAnswers {
	return human.FileAnswers{Directory: filepath.Join(dir, "answers")}
}

func commandParseError(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}
