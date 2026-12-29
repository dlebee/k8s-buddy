package monitor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Log streaming for a pod, or for every pod of a workload merged into one stream.

type LogOptions struct {
	Container string // "" = every container
	Pod       string // workloads: just this pod
	Tail      int64
	Follow    bool
	Previous  bool
	Since     time.Time // when set, lines from this time on instead of the last Tail lines
	Newest    bool      // with Since: no more than the last Tail of them
}

type LogLine struct {
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Time      string `json:"ts,omitempty"`
	Text      string `json:"text"`
}

type LogStream struct {
	Pod       string `json:"pod"`
	Container string `json:"container"`
}

type LogMeta struct {
	Streams   []LogStream `json:"streams"`
	Pods      []string    `json:"pods"`       // every pod behind the object
	Omitted   int         `json:"omitted"`    // pods left out over the cap
	Container []string    `json:"containers"` // containers of the (first) pod template
}

const (
	maxLogStreams = 40
	maxLogTail    = 5000
	maxLogLine    = 64 << 10
)

// StreamLogs calls meta once, then line for every log line (serialized), then end per stream that
// finishes, until ctx is cancelled or every stream ends.
func (m *Manager) StreamLogs(ctx context.Context, clusterName, kind, ns, name string, o LogOptions,
	meta func(LogMeta), line func(LogLine), end func(LogStream, error)) error {
	c, pods, err := m.podsOf(clusterName, kind, ns, name)
	if err != nil {
		return err
	}
	slices.SortFunc(pods, func(a, b *corev1.Pod) int { return strings.Compare(a.Name, b.Name) })
	md := LogMeta{Pods: []string{}, Container: []string{}, Streams: []LogStream{}}
	for _, p := range pods {
		md.Pods = append(md.Pods, p.Name)
	}
	if len(pods) > 0 {
		for _, ct := range pods[0].Spec.Containers {
			md.Container = append(md.Container, ct.Name)
		}
	}
	if o.Pod != "" {
		pods = slices.DeleteFunc(pods, func(p *corev1.Pod) bool { return p.Name != o.Pod })
		if len(pods) == 0 {
			return fmt.Errorf("pod %s is not part of %s", o.Pod, name)
		}
	}
	if o.Tail <= 0 || o.Tail > maxLogTail {
		o.Tail = min(max(o.Tail, 200), maxLogTail)
	}
	for _, p := range pods {
		for _, ct := range p.Spec.Containers {
			if o.Container != "" && ct.Name != o.Container {
				continue
			}
			if len(md.Streams) >= maxLogStreams {
				md.Omitted++
				break
			}
			md.Streams = append(md.Streams, LogStream{Pod: p.Name, Container: ct.Name})
		}
	}
	if o.Container != "" && len(md.Streams) == 0 {
		return fmt.Errorf("no container %q", o.Container)
	}
	meta(md)

	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range md.Streams {
		wg.Go(func() {
			err := c.streamOne(ctx, ns, s, o, func(l LogLine) { mu.Lock(); line(l); mu.Unlock() })
			mu.Lock()
			end(s, err)
			mu.Unlock()
		})
	}
	wg.Wait()
	return nil
}

func (c *cluster) streamOne(ctx context.Context, ns string, s LogStream, o LogOptions, emit func(LogLine)) error {
	return streamLogs(ctx, c.cs, ns, s, o, emit)
}

func streamLogs(ctx context.Context, cs kubernetes.Interface, ns string, s LogStream, o LogOptions, emit func(LogLine)) error {
	po := &corev1.PodLogOptions{Container: s.Container, Follow: o.Follow, Previous: o.Previous, Timestamps: true}
	if o.Since.IsZero() {
		tail := o.Tail
		po.TailLines = &tail
	} else {
		po.SinceTime = &metav1.Time{Time: o.Since}
		if o.Newest {
			po.TailLines = &o.Tail
		}
	}
	req := cs.CoreV1().Pods(ns).GetLogs(s.Pod, po)
	rc, err := req.Stream(ctx)
	if err != nil {
		return err
	}
	defer rc.Close()
	return readLogLines(ctx, rc, func(t string) {
		l := LogLine{Pod: s.Pod, Container: s.Container, Text: t}
		if ts, rest, ok := strings.Cut(t, " "); ok && len(ts) >= 20 && ts[4] == '-' && ts[10] == 'T' {
			l.Time, l.Text = ts, rest
		}
		emit(l)
	})
}

// readLogLines calls emit for every line of r. A line longer than maxLogLine is cut there and the
// rest of it dropped, so one huge line doesn't end the stream.
func readLogLines(ctx context.Context, r io.Reader, emit func(string)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(buf) < maxLogLine {
			buf = append(buf, chunk[:min(len(chunk), maxLogLine-len(buf))]...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if (err == nil || err == io.EOF) && len(buf) > 0 { // a broken stream's half line is dropped
			emit(strings.TrimRight(string(buf), "\r\n"))
		}
		buf = buf[:0]
		if err == io.EOF || (err != nil && ctx.Err() != nil) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
