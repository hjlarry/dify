// The Go half of measure.py. Each invocation measures one process and graph.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type workload struct {
	Name, Graph, Visible                  string
	Inputs                                engine.Fields
	Answer                                json.RawMessage
	Concurrency, Workers, Warmup, Samples int
}

func (job workload) measure() error {
	if job.Concurrency < 1 || job.Workers < 1 || job.Samples < 1 || job.Warmup < 1 {
		return fmt.Errorf("invalid workload")
	}
	var expected any
	if err := json.Unmarshal(job.Answer, &expected); err != nil {
		return err
	}
	want, err := json.Marshal(expected)
	if err != nil {
		return err
	}
	graph := []byte(job.Graph)
	compiler := workflow.Compiler()
	cache := engine.NewCache(compiler, 16)
	key := engine.PlanKey{Tenant: "bench", Workflow: "bench", App: "bench", Revision: "published"}
	sample := func() ([3]int64, error) {
		var record [3]int64
		start := time.Now()
		vars := engine.NewPool()
		for label, value := range job.Inputs {
			if err := vars.Set(engine.Selector{"start", label}, value); err != nil {
				return record, err
			}
		}
		if job.Name == "cold" {
			_, err := compiler.Compile(graph, "start")
			record[0] = time.Since(start).Nanoseconds()
			return record, err
		}
		plan, err := cache.Compile(key, graph)
		if err != nil {
			return record, err
		}
		var reply strings.Builder
		run := nodes.Runtime{}.Engine()
		run.Parallelism = job.Workers
		run.Visible = func(_ context.Context, event engine.Event) error {
			if event.Chunk.Text != "" {
				if record[1] == 0 {
					record[1] = time.Since(start).Nanoseconds()
				}
				reply.WriteString(event.Chunk.Text)
			}
			return nil
		}
		out, err := run.Run(context.Background(), plan, vars, func(_ context.Context, event engine.Event) error {
			if event.Kind == engine.GraphRunSucceeded {
				record[2] = time.Since(start).Nanoseconds()
			}
			return nil
		})
		record[0] = time.Since(start).Nanoseconds()
		if err != nil {
			return record, err
		}
		answer, err := json.Marshal(out.Outputs["answer"])
		if err != nil {
			return record, err
		}
		if out.Status != engine.Succeeded || string(answer) != string(want) || reply.String() != job.Visible {
			return record, fmt.Errorf("%s: %s outputs=%s visible=%q", out.Status, out.Error, answer, reply.String())
		}
		return record, nil
	}
	// Keep the full input queue out of the individual service times.
	cycle := func(n int) ([][3]int64, int64, error) {
		records := make([][3]int64, n)
		queue := make(chan int, n)
		var group sync.WaitGroup
		errs := make(chan error, job.Concurrency)
		start := time.Now()
		for range job.Concurrency {
			group.Go(func() {
				for i := range queue {
					result, err := sample()
					if err != nil {
						errs <- err
						return
					}
					records[i] = result
				}
			})
		}
		for i := range n {
			queue <- i
		}
		close(queue)
		group.Wait()
		elapsed := time.Since(start).Nanoseconds()
		close(errs)
		return records, elapsed, <-errs
	}
	if _, _, err = cycle(job.Warmup); err != nil {
		return err
	}
	records, elapsed, err := cycle(job.Samples)
	if err != nil {
		return err
	}
	var usage syscall.Rusage
	if err = syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"records": records, "elapsed": elapsed, "peak": usage.Maxrss})
}

func main() {
	var job workload
	err := json.NewDecoder(os.Stdin).Decode(&job)
	if err == nil {
		err = job.measure()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
