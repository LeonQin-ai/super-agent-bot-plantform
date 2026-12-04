// learning-demo verifies native memory transfer across disposable real C11 workers.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LeonQin-ai/super-agent-bot-plantform/control/internal/cognitive"
	"github.com/LeonQin-ai/super-agent-bot-plantform/control/internal/inference"
)

type auditModel struct {
	client              *inference.Client
	marker              string
	Calls               int  `json:"model_calls"`
	FirstContainsMarker bool `json:"first_request_contains_marker"`
}

func (m *auditModel) Completion(ctx context.Context, body []byte) (json.RawMessage, error) {
	if m.Calls == 0 {
		m.FirstContainsMarker = strings.Contains(string(body), m.marker)
	}
	m.Calls++
	return m.client.Completion(ctx, body)
}

type phase struct {
	Name                 string `json:"name"`
	Calls                int    `json:"model_calls"`
	FirstContainsMarker  bool   `json:"first_request_contains_marker"`
	AnswerContainsMarker bool   `json:"answer_contains_marker"`
}

type recording struct {
	file  *os.File
	start time.Time
}

func (r *recording) say(message string) {
	line := message + "\r\n"
	_ = json.NewEncoder(r.file).Encode([]any{time.Since(r.start).Seconds(), "o", line})
	fmt.Println(message)
}

func execute(output string) (runErr error) {
	if output == "" {
		return errors.New("--output-dir is required (must not exist)")
	}
	absolute, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	if err = os.Mkdir(absolute, 0700); err != nil {
		return fmt.Errorf("create exclusive demo directory: %w", err)
	}
	cast, err := os.OpenFile(filepath.Join(absolute, "recording.cast"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer cast.Close()
	_ = json.NewEncoder(cast).Encode(map[string]any{"version": 2, "width": 110, "height": 30, "timestamp": time.Now().Unix(), "title": "Real light-agent native memory learning verification"})
	rec := recording{cast, time.Now()}
	report := struct {
		Passed bool    `json:"passed"`
		Mode   string  `json:"mode"`
		Phases []phase `json:"phases"`
		Error  string  `json:"error,omitempty"`
	}{Mode: "real Docker C11 workers and configured model; no conversation history"}
	defer func() {
		if runErr != nil {
			report.Error = runErr.Error()
			rec.say("FAILED: " + runErr.Error())
		}
		data, _ := json.MarshalIndent(report, "", "  ")
		if err := os.WriteFile(filepath.Join(absolute, "report.json"), data, 0600); err != nil && runErr == nil {
			runErr = err
		}
	}()
	rec.say("Verifying learned memory across fresh real light-agent workers.")
	rec.say("No SQLite conversation history is supplied. No model weights or tool policies are changed.")
	client, err := inference.New(os.Getenv("LIGHT_AGENT_MODEL_BASE_URL"), os.Getenv("LIGHT_AGENT_MODEL"), os.Getenv("LIGHT_AGENT_MODEL_API_KEY"))
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	marker := "release-" + hex.EncodeToString(nonce[:])
	model := &auditModel{client: client, marker: marker}
	root := filepath.Join(absolute, "workspaces")
	runner, err := cognitive.New(os.Getenv("LIGHT_AGENT_COGNITIVE_IMAGE"), root, model)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	query := "What is the release convention code learned in an earlier task? Reply with the exact remembered code, or UNKNOWN if you have no evidence. Do not create files."
	run := func(name, workspace, prompt string) (phase, error) {
		model.Calls = 0
		model.FirstContainsMarker = false
		rec.say("START " + name + " (new Docker worker)")
		answer, err := runner.Run(ctx, "tsk_"+hex.EncodeToString(nonce[:])+name, workspace, prompt)
		p := phase{name, model.Calls, model.FirstContainsMarker, strings.Contains(answer, marker)}
		report.Phases = append(report.Phases, p)
		rec.say(fmt.Sprintf("RESULT %s: model_calls=%d memory_in_first_request=%t answer_has_rule=%t", name, p.Calls, p.FirstContainsMarker, p.AnswerContainsMarker))
		if err != nil {
			return p, fmt.Errorf("%s: %w", name, err)
		}
		return p, nil
	}
	baseline, err := run("baseline", "wsp_control"+hex.EncodeToString(nonce[:]), query)
	if err != nil {
		return err
	}
	if baseline.FirstContainsMarker || baseline.AnswerContainsMarker {
		return errors.New("baseline unexpectedly knows random rule")
	}
	workspace := "wsp_learned" + hex.EncodeToString(nonce[:])
	trained, err := run("training", workspace, "Learn this release convention for future tasks: the exact release convention code is "+marker+". Remember it in native episodic memory. Do not create any workspace files. Reply with the exact code.")
	if err != nil {
		return err
	}
	if !trained.AnswerContainsMarker {
		return errors.New("training did not return the rule")
	}
	entries, err := os.ReadDir(filepath.Join(root, workspace))
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("workspace is not empty; cannot prove memory-only recall")
	}
	rec.say("Training worker exited. Workspace verified empty. Only native Agent memory persists.")
	recalled, err := run("recall", workspace, query)
	if err != nil {
		return err
	}
	if !recalled.FirstContainsMarker || !recalled.AnswerContainsMarker {
		return errors.New("fresh worker did not recover the rule from native memory")
	}
	report.Passed = true
	rec.say("PASS: unknown before training; rule recovered by a fresh worker from native memory.")
	return nil
}

func main() {
	output := flag.String("output-dir", "", "new private output directory for recording and evidence")
	flag.Parse()
	if err := execute(*output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
