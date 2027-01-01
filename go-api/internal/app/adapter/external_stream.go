package adapter

import (
	"bufio"
	"bytes"
	"io"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// A bounded SSE window can end before the task. Once an ID is known we
// continue with GetTask, never a second business Send.
func externalStream(r io.Reader, token, agentEndpoint string) (domain.ExternalReceipt, error) {
	var task map[string]any
	var data bytes.Buffer
	var last domain.ExternalReceipt
	input := &io.LimitedReader{R: r, N: (64 << 20) + 1}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), maxExternalBody)
	count := 0
	process := func() (bool, error) {
		if data.Len() == 0 {
			return false, nil
		}
		count++
		if count > 10000 {
			return false, domain.ErrExternalRequest
		}
		doc, err := strictObject(data.Bytes())
		data.Reset()
		if err != nil || !domain.ValidExternalResponse(doc) {
			return false, domain.ErrExternalRequest
		}
		if task == nil {
			first, err := externalReceipt(doc, token, agentEndpoint)
			if err != nil {
				return false, err
			}
			last = first
			if first.Task == "" {
				return true, nil
			}
			task = doc["task"].(map[string]any)
		} else {
			if err := applyExternalUpdate(task, doc); err != nil {
				return false, err
			}
		}
		status := task["status"].(map[string]any)
		switch status["state"] {
		case "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING":
			return false, nil
		}
		last, err = externalReceipt(map[string]any{"task": task}, token, agentEndpoint)
		return true, err
	}
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			done, err := process()
			if err != nil {
				break
			}
			if done {
				return last, nil
			}
			continue
		}
		if raw, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if data.Len()+len(raw)+1 > maxExternalBody {
				break
			}
			data.Write(bytes.TrimPrefix(raw, []byte(" ")))
			data.WriteByte('\n')
		}
	}
	if input.N > 0 && scanner.Err() == nil && data.Len() > 0 {
		if done, err := process(); done && err == nil {
			return last, nil
		}
	}
	if last.Task != "" && last.State != "completed" {
		return last, nil
	}
	return domain.ExternalReceipt{}, &domain.ExternalWireError{Code: "invalid_stream", Uncertain: true}
}

func applyExternalUpdate(task, doc map[string]any) error {
	update, status := doc["statusUpdate"].(map[string]any)
	if !status {
		update, _ = doc["artifactUpdate"].(map[string]any)
	}
	if update == nil || update["taskId"] != task["id"] || task["contextId"] != nil && task["contextId"] != update["contextId"] {
		return domain.ErrExternalRequest
	}
	task["contextId"] = update["contextId"]
	if status {
		task["status"] = update["status"]
		task["metadata"] = update["metadata"]
		return nil
	}
	artifact := update["artifact"].(map[string]any)
	artifacts, _ := task["artifacts"].([]any)
	for i, v := range artifacts {
		old := v.(map[string]any)
		if old["artifactId"] != artifact["artifactId"] {
			continue
		}
		if update["append"] == true {
			old["parts"] = append(old["parts"].([]any), artifact["parts"].([]any)...)
		} else {
			artifacts[i] = artifact
		}
		return nil
	}
	if update["append"] == true {
		return domain.ErrExternalRequest
	}
	task["artifacts"] = append(artifacts, artifact)
	return nil
}
