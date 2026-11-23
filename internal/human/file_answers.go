package human

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// FileAnswers stores each accepted answer as an immutable JSON file.
type FileAnswers struct {
	Directory string
}

var _ AnswerReader = FileAnswers{}

func (r FileAnswers) Find(ctx context.Context, requestID string) (Answer, bool, error) {
	if err := ctx.Err(); err != nil {
		return Answer{}, false, err
	}
	path, err := r.path(requestID)
	if err != nil {
		return Answer{}, false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Answer{}, false, nil
	}
	if err != nil {
		return Answer{}, false, err
	}

	var answer Answer
	if err := json.Unmarshal(data, &answer); err != nil {
		return Answer{}, false, fmt.Errorf("read answer %q: %w", requestID, err)
	}
	if err := validateAnswer(answer); err != nil {
		return Answer{}, false, fmt.Errorf("read answer %q: %w", requestID, err)
	}
	return answer, true, nil
}

// Register accepts an answer once. Redelivery of the same answer succeeds.
func (r FileAnswers) Register(ctx context.Context, requestID string, answer Answer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := r.path(requestID)
	if err != nil {
		return err
	}
	if err := validateAnswer(answer); err != nil {
		return err
	}

	if err := os.MkdirAll(r.Directory, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(r.Directory, ".answer-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())

	writeErr := json.NewEncoder(file).Encode(answer)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// A hard link publishes the closed file atomically and never replaces an
	// answer concurrently registered by another process.
	err = os.Link(file.Name(), path)
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	existing, found, err := r.Find(ctx, requestID)
	if err != nil {
		return err
	}
	if !found || existing != answer {
		return ErrAnswerConflict
	}
	return nil
}

func (r FileAnswers) path(requestID string) (string, error) {
	if requestID == "" || len(requestID) > 128 ||
		strings.ContainsFunc(requestID, func(c rune) bool {
			return !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' ||
				c >= 'a' && c <= 'z' || c == '_' || c == '-')
		}) {
		return "", fmt.Errorf("invalid request ID %q", requestID)
	}
	return filepath.Join(r.Directory, requestID+".json"), nil
}

func validateAnswer(answer Answer) error {
	if strings.TrimSpace(answer.Text) == "" || !utf8.ValidString(answer.Text) {
		return errors.New("answer must contain nonblank UTF-8 text")
	}
	return nil
}
