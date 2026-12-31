// Package adapter implements outbound workflow service protocols.
package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain/fragment"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Sandbox connects only to the administrator-configured Dify sandbox. Node
// code and Jinja templates are never evaluated in the API or worker process.
type Sandbox struct {
	endpoint, key string
	client        *http.Client
}

func NewSandbox(endpoint, key string, timeout time.Duration) (*Sandbox, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid sandbox endpoint")
	}
	if timeout <= 0 {
		timeout = time.Minute
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{
		DialContext:  (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		MaxIdleConns: 100, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 1 << 20,
	}}
	return &Sandbox{endpoint: u.JoinPath("v1", "sandbox", "run").String(), key: key, client: client}, nil
}
func (s *Sandbox) Close() { s.client.CloseIdleConnections() }

type sandboxRequest struct {
	Language string `json:"language"`
	Code     string `json:"code"`
	Preload  string `json:"preload"`
	Network  bool   `json:"enable_network"`
}

func sandboxError(message string, uncertain bool) error {
	return &engine.NodeError{Type: "CodeExecutionError", Message: message, Uncertain: uncertain}
}

func assemble(language, source string, inputs engine.Fields) (sandboxRequest, error) {
	req := sandboxRequest{Network: true}
	if inputs == nil {
		inputs = engine.Fields{}
	}
	raw, err := json.Marshal(inputs)
	if err != nil {
		return req, sandboxError("Invalid sandbox inputs", false)
	}
	args := base64.StdEncoding.EncodeToString(raw)
	const decode = `
import json
from base64 import b64decode
inputs_obj = json.loads(b64decode('%s').decode('utf-8'))
`
	switch language {
	case "python3":
		req.Language = "python3"
		req.Code = source + "\n" + fmt.Sprintf(decode, args) + `output_obj = main(**inputs_obj)
print('<<RESULT>>' + json.dumps(output_obj, indent=4) + '<<RESULT>>')
`
	case "javascript":
		req.Language = "nodejs"
		req.Code = source + "\n" + fmt.Sprintf(`
var inputs_obj = JSON.parse(Buffer.from('%s', 'base64').toString('utf-8'))
var output_obj = main(inputs_obj)
console.log('<<RESULT>>' + JSON.stringify(output_obj) + '<<RESULT>>')
`, args)
	case "jinja2", "jinja2-immutable":
		req.Language = "python3"
		env := "SandboxedEnvironment"
		if language == "jinja2-immutable" {
			env = "ImmutableSandboxedEnvironment"
			req.Network = false
		}
		req.Preload = fmt.Sprintf(`from jinja2.sandbox import %[1]s
from base64 import b64decode
%[1]s().from_string('{{s}}').render(s='a')
`, env)
		req.Code = fmt.Sprintf(decode, args) + fmt.Sprintf(`from jinja2.sandbox import %[1]s
template_code = b64decode('%[2]s').decode('utf-8')
output = %[1]s().from_string(template_code).render(**inputs_obj)
print('<<RESULT>>' + output + '<<RESULT>>')
`, env, base64.StdEncoding.EncodeToString([]byte(source)))
	default:
		return req, sandboxError("Unsupported language "+language, false)
	}
	return req, nil
}

const maxSandboxBytes = 32 << 20

func (s *Sandbox) send(ctx context.Context, payload sandboxRequest) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s == nil || s.key == "" {
		return "", sandboxError("Code execution service is unavailable", false)
	}
	body, err := json.Marshal(payload)
	if err != nil || len(body) > maxSandboxBytes {
		return "", sandboxError("Invalid code execution request", false)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Api-Key", s.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", sandboxError("Failed to execute code, please check if the sandbox service is running.", true)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusServiceUnavailable {
		return "", sandboxError("Code execution service is unavailable", false)
	}
	if resp.StatusCode != http.StatusOK {
		return "", sandboxError(fmt.Sprintf("Failed to execute code, got status code %d, please check if the sandbox service is running", resp.StatusCode), true)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSandboxBytes+1))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var result struct {
		Code    *int
		Message string
		Data    *struct{ Stdout, Error string }
	}
	if err != nil || len(raw) > maxSandboxBytes || json.Unmarshal(raw, &result) != nil || result.Code == nil {
		return "", sandboxError("Failed to parse response", true)
	}
	if *result.Code != 0 {
		return "", sandboxError(fmt.Sprintf("Got error code: %d. Got error msg: %s", *result.Code, result.Message), false)
	}
	if result.Data == nil {
		return "", sandboxError("Failed to parse response", true)
	}
	if result.Data.Error != "" {
		return "", sandboxError(result.Data.Error, false)
	}
	return result.Data.Stdout, nil
}

// The code tool runs a script with raw stdout. Only Code and Template nodes
// use the entry point and result markers generated by assemble.
func (s *Sandbox) script(ctx context.Context, language, source string) (string, error) {
	switch language {
	case "python3":
	case "javascript":
		language = "nodejs"
	default:
		return "", sandboxError("Only python3 and javascript are supported, not "+language, false)
	}
	return s.send(ctx, sandboxRequest{Language: language, Code: source, Network: true})
}

func (s *Sandbox) run(ctx context.Context, language, source string, inputs engine.Fields) (string, error) {
	payload, err := assemble(language, source, inputs)
	if err != nil {
		return "", err
	}
	stdout, err := s.send(ctx, payload)
	if err != nil {
		return "", err
	}
	const tag = "<<RESULT>>"
	_, tail, ok := strings.Cut(stdout, tag)
	end := strings.LastIndex(tail, tag)
	if !ok || end < 0 {
		return "", sandboxError("Failed to parse result: no result tag found in response.", true)
	}
	return tail[:end], nil
}

func (s *Sandbox) Render(ctx context.Context, source string, inputs engine.Fields) (string, error) {
	return s.run(ctx, "jinja2", source, inputs)
}

// RenderImmutable evaluates an isolated template without network access
// or mutations of the supplied collections.
func (s *Sandbox) RenderImmutable(ctx context.Context, source string, inputs map[string]any) (string, error) {
	return s.run(ctx, "jinja2-immutable", source, inputs)
}

func (s *Sandbox) Execute(ctx context.Context, language, source string, inputs engine.Fields) (engine.Fields, error) {
	if language != "python3" && language != "javascript" {
		return nil, sandboxError("Unsupported language "+language, false)
	}
	raw, err := s.run(ctx, language, source, inputs)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var fields engine.Fields
	if !json.Valid([]byte(raw)) || d.Decode(&fields) != nil || fields == nil {
		return nil, sandboxError("Result must be a JSON object", true)
	}
	return scientificNumbers(fields).(engine.Fields), nil
}

var scientific = regexp.MustCompile(`(?i)^-?[0-9]+\.?[0-9]*e[+-][0-9]+$`)

func scientificNumbers(value any) any {
	switch x := value.(type) {
	case engine.Fields:
		for key, v := range x {
			x[key] = scientificNumbers(v)
		}
	case []any:
		for i, v := range x {
			x[i] = scientificNumbers(v)
		}
	case string:
		if scientific.MatchString(x) {
			if number, err := strconv.ParseFloat(x, 64); err == nil && !math.IsInf(number, 0) {
				return number
			}
		}
	}
	return value
}

// ParseTemplate only parses the generated Jinja source. The configured
// execution sandbox owns the exact same parser used at render time.
// Never compile or render a generated template to validate its syntax.
func (s *Sandbox) ParseTemplate(ctx context.Context, source string) (bool, error) {
	if !strings.Contains(source, "{{") && !strings.Contains(source, "{%") && !strings.Contains(source, "{#") {
		return true, nil
	}
	const preload = `from jinja2.sandbox import SandboxedEnvironment
from jinja2 import TemplateSyntaxError
from base64 import b64decode
SandboxedEnvironment().parse('{{s}}')
`
	const parse = `from jinja2.sandbox import SandboxedEnvironment
from jinja2 import TemplateSyntaxError
from base64 import b64decode
try:
    SandboxedEnvironment().parse(b64decode('%s').decode('utf-8'))
except TemplateSyntaxError:
    print('syntax-error')
else:
    print('valid')
`
	out, err := s.send(ctx, sandboxRequest{Language: "python3", Preload: preload, Code: fmt.Sprintf(parse, base64.StdEncoding.EncodeToString([]byte(source))), Network: false})
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(out) {
	case "valid":
		return true, nil
	case "syntax-error":
		return false, nil
	default:
		return false, sandboxError("Invalid template validation result", false)
	}
}

// PythonSignature parses only the submitted source. The interpreter runs
// this fixed parser in the existing sandbox with network access disabled.
func (s *Sandbox) PythonSignature(ctx context.Context, source string) (fragment.PythonSignature, error) {
	const imports = `import ast, json
from base64 import b64decode
`
	const parser = `try:
    tree = ast.parse(b64decode('%s').decode('utf-8'))
except (SyntaxError, RecursionError, ValueError):
    print(json.dumps({"valid": False, "count": 0}))
else:
    mains = [node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name == 'main']
    result = {"valid": True, "count": len(mains)}
    if len(mains) == 1:
        args = mains[0].args
        result["positional_only"] = bool(args.posonlyargs)
        result["parameters"] = [arg.arg for arg in args.args + args.kwonlyargs]
    print(json.dumps(result))
`
	var signature fragment.PythonSignature
	raw, err := s.send(ctx, sandboxRequest{Language: "python3", Preload: imports, Network: false, Code: imports + fmt.Sprintf(parser, base64.StdEncoding.EncodeToString([]byte(source)))})
	if err != nil {
		return signature, err
	}
	var result struct {
		fragment.PythonSignature
		Valid *bool `json:"valid"`
	}
	if json.Unmarshal([]byte(raw), &result) != nil || result.Valid == nil || result.Count < 0 || result.Count == 1 && result.Parameters == nil {
		return signature, sandboxError("Invalid code validation result", false)
	}
	signature = result.PythonSignature
	signature.Valid = *result.Valid
	return signature, nil
}
