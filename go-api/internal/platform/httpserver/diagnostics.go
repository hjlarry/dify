package httpserver

import (
	"bytes"
	"net/http"
	"os"
	"runtime"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
)

type activeThread struct {
	ID    uint64 `json:"id"`
	Name  string `json:"name"`
	Alive bool   `json:"is_alive"`
}

// Go schedules each request as a goroutine. Expose only its runtime ID and
// function name. Never return stack arguments, file paths or caller frames.
func threadSnapshot(buf []byte) []activeThread {
	threads := []activeThread{}
	for len(buf) > 0 {
		var block []byte
		block, buf, _ = bytes.Cut(buf, []byte("\n\n"))
		header, frames, ok := bytes.Cut(block, []byte("\n"))
		if !ok || !bytes.HasPrefix(header, []byte("goroutine ")) {
			continue
		}
		number, _, _ := bytes.Cut(header[len("goroutine "):], []byte(" "))
		id, err := strconv.ParseUint(string(number), 10, 64)
		if err != nil || id == 0 {
			continue
		}
		frame, _, _ := bytes.Cut(frames, []byte("\n"))
		name := "goroutine"
		if n := bytes.LastIndexByte(frame, '('); n > 0 {
			fn := frame[:n]
			name = string(fn[bytes.LastIndexByte(fn, '/')+1:])
		}
		threads = append(threads, activeThread{ID: id, Name: name, Alive: true})
	}
	return threads
}

func Threads(w http.ResponseWriter, _ *http.Request) {
	for size := 128 << 10; size <= 16<<20; size *= 2 {
		raw := make([]byte, size)
		n := runtime.Stack(raw, true)
		if n == size {
			continue
		}
		threads := threadSnapshot(raw[:n])
		WriteJSON(w, 200, map[string]any{"pid": os.Getpid(), "thread_num": len(threads), "threads": threads})
		return
	}
	WriteError(w, 503, "service_unavailable", "Thread snapshot exceeds the diagnostic limit.")
}

func PoolStats(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if pool == nil {
			WriteError(w, 503, "service_unavailable", "Database pool is unavailable.")
			return
		}
		stat := pool.Stat()
		cfg := pool.Config()
		// pgxpool has a fixed maximum and no SQLAlchemy-style overflow.
		WriteJSON(w, 200, map[string]any{
			"pid": os.Getpid(), "pool_size": stat.MaxConns(), "checked_in_connections": stat.IdleConns(),
			"checked_out_connections": stat.AcquiredConns(), "overflow_connections": 0,
			"connection_timeout": cfg.ConnConfig.ConnectTimeout.Seconds(), "recycle_time": cfg.MaxConnLifetime.Seconds(),
		})
	}
}
