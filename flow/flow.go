package flow

import (
	"hash/fnv"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultMaxEvents = 4096
	defaultMaxErrors = 512
)

// FuncMeta describes a statically instrumented function.
type FuncMeta struct {
	ID       uint32 `json:"id"`
	Pkg      string `json:"pkg"`
	Receiver string `json:"receiver,omitempty"`
	Name     string `json:"name"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

// FullName returns a human-readable qualified name for the function.
func (f FuncMeta) FullName() string {
	if f.Receiver != "" {
		return f.Pkg + ".(" + f.Receiver + ")." + f.Name
	}
	return f.Pkg + "." + f.Name
}

// EdgeKey uniquely identifies a directed call edge (optionally scoped by TestID).
type EdgeKey struct {
	TestID   string
	CallerID uint32
	CalleeID uint32
	Async    bool
}

// Edge represents aggregated call statistics between a caller and callee.
type Edge struct {
	TestID     string `json:"test_id,omitempty"`
	CallerID   uint32 `json:"caller_id"`
	CallerName string `json:"caller_name,omitempty"`
	CalleeID   uint32 `json:"callee_id"`
	CalleeName string `json:"callee_name,omitempty"`
	Async      bool   `json:"async,omitempty"`
	Count      uint64 `json:"count"`
	TotalNs    int64  `json:"total_ns"`
	MaxNs      int64  `json:"max_ns"`
}

// Event represents a single function enter, exit, or error occurrence.
type Event struct {
	Seq        uint64 `json:"seq"`
	Timestamp  int64  `json:"timestamp_ns"`
	Type       string `json:"type"` // "enter", "exit", "error"
	TestID     string `json:"test_id,omitempty"`
	Goid       uint64 `json:"goid"`
	CallerID   uint32 `json:"caller_id,omitempty"`
	CalleeID   uint32 `json:"callee_id"`
	CallerName string `json:"caller_name,omitempty"`
	CalleeName string `json:"callee_name,omitempty"`
	Async      bool   `json:"async,omitempty"`
	Depth      int    `json:"depth"`
	DurationNs int64  `json:"duration_ns,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ErrorEvent captures the exact function where err != nil was returned.
type ErrorEvent struct {
	Seq       uint64 `json:"seq"`
	Timestamp int64  `json:"timestamp_ns"`
	TestID    string `json:"test_id,omitempty"`
	Goid      uint64 `json:"goid"`
	FuncID    uint32 `json:"func_id"`
	FuncName  string `json:"func_name,omitempty"`
	Error     string `json:"error"`
}

// Snapshot is a point-in-time view of the recorded execution flow.
type Snapshot struct {
	Enabled             bool                `json:"enabled"`
	TestID              string              `json:"test_id,omitempty"`
	Funcs               map[uint32]FuncMeta `json:"funcs"`
	Edges               []Edge              `json:"edges"`
	Events              []Event             `json:"events"`
	Errors              []ErrorEvent        `json:"errors"`
	DroppedEvents       uint64              `json:"dropped_events"`        // Live SSE subscriber drops (0 means lossless streaming)
	EvictedEvents       uint64              `json:"evicted_events"`        // Old events rolled out of the in-memory snapshot ring buffer
	StreamDroppedEvents uint64              `json:"stream_dropped_events"` // Alias for live SSE subscriber drops
}

type stackFrame struct {
	funcID    uint32
	callerID  uint32
	async     bool
	startNano int64
}

type goroutineState struct {
	stack        []stackFrame
	parentFuncID uint32
	testID       string
}

type tracker struct {
	enabled       atomic.Bool
	seq           atomic.Uint64
	evicted       atomic.Uint64
	streamDropped atomic.Uint64

	// Per-goroutine shadow stacks.
	gMu     sync.Mutex
	gStates map[uint64]*goroutineState

	// Metadata, aggregated edges, true O(1) circular ring buffers for events & errors.
	mu        sync.RWMutex
	funcs     map[uint32]FuncMeta
	edges     map[EdgeKey]*Edge
	events    []Event
	eventPos  int
	eventFull bool
	maxEvents int
	errors    []ErrorEvent
	errorPos  int
	errorFull bool
	maxErrors int

	// Live subscribers (for batched SSE streaming).
	subMu sync.RWMutex
	subs  map[uint64]chan Event
	subID uint64
}

var defaultTracker = newTracker()

func newTracker() *tracker {
	t := &tracker{
		gStates:   make(map[uint64]*goroutineState),
		funcs:     make(map[uint32]FuncMeta),
		edges:     make(map[EdgeKey]*Edge),
		maxEvents: defaultMaxEvents,
		maxErrors: defaultMaxErrors,
		subs:      make(map[uint64]chan Event),
	}
	if os.Getenv("GOCOCO_FLOW_ENABLED") == "false" || os.Getenv("GOCOCO_FLOW_ENABLED") == "0" {
		t.enabled.Store(false)
	} else {
		t.enabled.Store(true)
	}
	return t
}

// HashFuncID computes a deterministic non-zero uint32 ID for a function.
func HashFuncID(pkg, receiver, name string, line int) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(pkg))
	_, _ = h.Write([]byte("."))
	_, _ = h.Write([]byte(receiver))
	_, _ = h.Write([]byte("."))
	_, _ = h.Write([]byte(name))
	_, _ = h.Write([]byte(":"))
	// Encode line as decimal bytes without importing strconv/fmt.
	var num [12]byte
	i := len(num)
	n := line
	if n == 0 {
		i--
		num[i] = '0'
	} else {
		for n > 0 {
			i--
			num[i] = byte('0' + n%10)
			n /= 10
		}
	}
	_, _ = h.Write(num[i:])
	v := h.Sum32()
	if v == 0 {
		return 1
	}
	return v
}

// SetEnabled enables or disables runtime flow recording dynamically.
func SetEnabled(v bool) {
	defaultTracker.enabled.Store(v)
}

// IsEnabled reports whether flow recording is currently enabled.
func IsEnabled() bool {
	return defaultTracker.enabled.Load()
}

// RegisterFuncs registers static function metadata emitted at compile time.
func RegisterFuncs(metas []FuncMeta) {
	defaultTracker.mu.Lock()
	defer defaultTracker.mu.Unlock()
	for _, m := range metas {
		defaultTracker.funcs[m.ID] = m
	}
}

// SetTestID binds a TestID (e.g. from HTTP header X-Test-ID) to the current goroutine.
// It returns a restore function that resets the previous TestID.
func SetTestID(testID string) func() {
	goid := getGoroutineID()
	defaultTracker.gMu.Lock()
	st := defaultTracker.getOrCreateGStateLocked(goid)
	prev := st.testID
	st.testID = testID
	defaultTracker.gMu.Unlock()

	return func() {
		defaultTracker.gMu.Lock()
		if cur, ok := defaultTracker.gStates[goid]; ok {
			cur.testID = prev
			if len(cur.stack) == 0 && cur.testID == "" && cur.parentFuncID == 0 {
				delete(defaultTracker.gStates, goid)
			}
		}
		defaultTracker.gMu.Unlock()
	}
}

// CurrentTestID returns the TestID bound to the current goroutine, if any.
func CurrentTestID() string {
	goid := getGoroutineID()
	defaultTracker.gMu.Lock()
	defer defaultTracker.gMu.Unlock()
	if st, ok := defaultTracker.gStates[goid]; ok {
		return st.testID
	}
	return ""
}

func (t *tracker) getOrCreateGStateLocked(goid uint64) *goroutineState {
	st, ok := t.gStates[goid]
	if !ok {
		st = &goroutineState{
			stack: make([]stackFrame, 0, 8),
		}
		t.gStates[goid] = st
	}
	return st
}

// Enter records entry into the function identified by funcID and returns a start timestamp.
// Returns 0 immediately when flow recording is disabled.
func Enter(funcID uint32) int64 {
	if !defaultTracker.enabled.Load() {
		return 0
	}

	now := time.Now().UnixNano()
	goid := getGoroutineID()

	defaultTracker.gMu.Lock()
	st := defaultTracker.getOrCreateGStateLocked(goid)
	var callerID uint32
	var async bool
	if n := len(st.stack); n > 0 {
		callerID = st.stack[n-1].funcID
	} else if st.parentFuncID != 0 {
		callerID = st.parentFuncID
		async = true
	}
	depth := len(st.stack)
	testID := st.testID
	st.stack = append(st.stack, stackFrame{
		funcID:    funcID,
		callerID:  callerID,
		async:     async,
		startNano: now,
	})
	defaultTracker.gMu.Unlock()

	defaultTracker.recordEnter(now, testID, goid, callerID, funcID, async, depth)
	return now
}

// Exit records exit from the function identified by funcID.
func Exit(funcID uint32, startNano int64) {
	if startNano == 0 {
		return
	}

	now := time.Now().UnixNano()
	dur := now - startNano
	if dur < 0 {
		dur = 0
	}
	goid := getGoroutineID()

	var callerID uint32
	var async bool
	var depth int
	var testID string

	defaultTracker.gMu.Lock()
	if st, ok := defaultTracker.gStates[goid]; ok {
		testID = st.testID
		// Pop matching frame (resilient against panics skipping frames).
		for i := len(st.stack) - 1; i >= 0; i-- {
			if st.stack[i].funcID == funcID {
				callerID = st.stack[i].callerID
				async = st.stack[i].async
				depth = i
				st.stack = st.stack[:i]
				break
			}
		}
		if len(st.stack) == 0 && st.testID == "" && st.parentFuncID == 0 {
			delete(defaultTracker.gStates, goid)
		}
	}
	defaultTracker.gMu.Unlock()

	defaultTracker.recordExit(now, testID, goid, callerID, funcID, async, depth, dur)
}

// CheckError records err if non-nil and returns it unchanged.
// Designed to be inserted directly around error return expressions.
func CheckError(funcID uint32, err error) error {
	if err != nil && defaultTracker.enabled.Load() {
		RecordError(funcID, err)
	}
	return err
}

// RecordError records an error returned by funcID.
func RecordError(funcID uint32, err error) {
	if err == nil || !defaultTracker.enabled.Load() {
		return
	}
	now := time.Now().UnixNano()
	goid := getGoroutineID()
	testID := CurrentTestID()
	errText := err.Error()

	defaultTracker.mu.Lock()
	fnName := defaultTracker.funcNameLocked(funcID)
	seq := defaultTracker.seq.Add(1)
	ev := ErrorEvent{
		Seq:       seq,
		Timestamp: now,
		TestID:    testID,
		Goid:      goid,
		FuncID:    funcID,
		FuncName:  fnName,
		Error:     errText,
	}
	if len(defaultTracker.errors) < defaultTracker.maxErrors {
		defaultTracker.errors = append(defaultTracker.errors, ev)
	} else {
		defaultTracker.errors[defaultTracker.errorPos] = ev
		defaultTracker.errorPos = (defaultTracker.errorPos + 1) % defaultTracker.maxErrors
		defaultTracker.errorFull = true
	}

	flowEv := Event{
		Seq:        seq,
		Timestamp:  now,
		Type:       "error",
		TestID:     testID,
		Goid:       goid,
		CalleeID:   funcID,
		CalleeName: fnName,
		Error:      errText,
	}
	defaultTracker.appendEventLocked(flowEv)
	defaultTracker.mu.Unlock()

	defaultTracker.broadcast(flowEv)
}

// GoWrap captures the calling goroutine's current function and TestID, returning a
// wrapped function that propagates both into the spawned goroutine.
func GoWrap(fn func()) func() {
	if !defaultTracker.enabled.Load() {
		return fn
	}

	parentGoid := getGoroutineID()
	var parentFuncID uint32
	var testID string

	defaultTracker.gMu.Lock()
	if st, ok := defaultTracker.gStates[parentGoid]; ok {
		testID = st.testID
		if n := len(st.stack); n > 0 {
			parentFuncID = st.stack[n-1].funcID
		} else {
			parentFuncID = st.parentFuncID
		}
	}
	defaultTracker.gMu.Unlock()

	return func() {
		childGoid := getGoroutineID()
		defaultTracker.gMu.Lock()
		st := defaultTracker.getOrCreateGStateLocked(childGoid)
		st.parentFuncID = parentFuncID
		st.testID = testID
		defaultTracker.gMu.Unlock()

		defer func() {
			defaultTracker.gMu.Lock()
			delete(defaultTracker.gStates, childGoid)
			defaultTracker.gMu.Unlock()
		}()

		fn()
	}
}

func (t *tracker) funcNameLocked(id uint32) string {
	if id == 0 {
		return "<root>"
	}
	if m, ok := t.funcs[id]; ok {
		return m.FullName()
	}
	return ""
}

func (t *tracker) appendEventLocked(ev Event) {
	if len(t.events) < t.maxEvents {
		t.events = append(t.events, ev)
		return
	}
	t.evicted.Add(1)
	t.events[t.eventPos] = ev
	t.eventPos = (t.eventPos + 1) % t.maxEvents
	t.eventFull = true
}

func (t *tracker) recordEnter(now int64, testID string, goid uint64, callerID, calleeID uint32, async bool, depth int) {
	t.mu.Lock()
	key := EdgeKey{
		TestID:   testID,
		CallerID: callerID,
		CalleeID: calleeID,
		Async:    async,
	}
	edge, ok := t.edges[key]
	if !ok {
		edge = &Edge{
			TestID:     testID,
			CallerID:   callerID,
			CallerName: t.funcNameLocked(callerID),
			CalleeID:   calleeID,
			CalleeName: t.funcNameLocked(calleeID),
			Async:      async,
		}
		t.edges[key] = edge
	}
	edge.Count++

	ev := Event{
		Seq:        t.seq.Add(1),
		Timestamp:  now,
		Type:       "enter",
		TestID:     testID,
		Goid:       goid,
		CallerID:   callerID,
		CalleeID:   calleeID,
		CallerName: edge.CallerName,
		CalleeName: edge.CalleeName,
		Async:      async,
		Depth:      depth,
	}
	t.appendEventLocked(ev)
	t.mu.Unlock()

	t.broadcast(ev)
}

func (t *tracker) recordExit(now int64, testID string, goid uint64, callerID, calleeID uint32, async bool, depth int, dur int64) {
	t.mu.Lock()
	key := EdgeKey{
		TestID:   testID,
		CallerID: callerID,
		CalleeID: calleeID,
		Async:    async,
	}
	var callerName, calleeName string
	if edge, ok := t.edges[key]; ok {
		edge.TotalNs += dur
		if dur > edge.MaxNs {
			edge.MaxNs = dur
		}
		callerName = edge.CallerName
		calleeName = edge.CalleeName
	} else {
		callerName = t.funcNameLocked(callerID)
		calleeName = t.funcNameLocked(calleeID)
	}

	ev := Event{
		Seq:        t.seq.Add(1),
		Timestamp:  now,
		Type:       "exit",
		TestID:     testID,
		Goid:       goid,
		CallerID:   callerID,
		CalleeID:   calleeID,
		CallerName: callerName,
		CalleeName: calleeName,
		Async:      async,
		Depth:      depth,
		DurationNs: dur,
	}
	t.appendEventLocked(ev)
	t.mu.Unlock()

	t.broadcast(ev)
}

func (t *tracker) broadcast(ev Event) {
	t.subMu.RLock()
	if len(t.subs) == 0 {
		t.subMu.RUnlock()
		return
	}
	for _, ch := range t.subs {
		select {
		case ch <- ev:
		default:
			t.streamDropped.Add(1)
		}
	}
	t.subMu.RUnlock()
}

// Subscribe registers a non-blocking live event channel and returns an unsubscribe function.
func Subscribe(bufSize int) (<-chan Event, func()) {
	if bufSize <= 0 {
		bufSize = 256
	}
	ch := make(chan Event, bufSize)
	defaultTracker.subMu.Lock()
	defaultTracker.subID++
	id := defaultTracker.subID
	defaultTracker.subs[id] = ch
	defaultTracker.subMu.Unlock()

	unsub := func() {
		defaultTracker.subMu.Lock()
		if c, ok := defaultTracker.subs[id]; ok {
			delete(defaultTracker.subs, id)
			close(c)
		}
		defaultTracker.subMu.Unlock()
	}
	return ch, unsub
}

// GetSnapshot returns a snapshot of recorded execution flow.
// If testID is non-empty, only edges, events, and errors matching that TestID are included.
func GetSnapshot(testID string) *Snapshot {
	defaultTracker.mu.RLock()
	defer defaultTracker.mu.RUnlock()

	funcs := make(map[uint32]FuncMeta, len(defaultTracker.funcs))
	for k, v := range defaultTracker.funcs {
		funcs[k] = v
	}

	edges := make([]Edge, 0, len(defaultTracker.edges))
	for _, e := range defaultTracker.edges {
		if testID != "" && e.TestID != testID {
			continue
		}
		cp := *e
		if cp.CallerName == "" {
			cp.CallerName = defaultTracker.funcNameLocked(cp.CallerID)
		}
		if cp.CalleeName == "" {
			cp.CalleeName = defaultTracker.funcNameLocked(cp.CalleeID)
		}
		edges = append(edges, cp)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].TestID != edges[j].TestID {
			return edges[i].TestID < edges[j].TestID
		}
		if edges[i].CallerID != edges[j].CallerID {
			return edges[i].CallerID < edges[j].CallerID
		}
		if edges[i].CalleeID != edges[j].CalleeID {
			return edges[i].CalleeID < edges[j].CalleeID
		}
		return !edges[i].Async && edges[j].Async
	})

	events := make([]Event, 0, len(defaultTracker.events))
	if defaultTracker.eventFull {
		for i := defaultTracker.eventPos; i < len(defaultTracker.events); i++ {
			ev := defaultTracker.events[i]
			if testID == "" || ev.TestID == testID {
				events = append(events, ev)
			}
		}
		for i := 0; i < defaultTracker.eventPos; i++ {
			ev := defaultTracker.events[i]
			if testID == "" || ev.TestID == testID {
				events = append(events, ev)
			}
		}
	} else {
		for _, ev := range defaultTracker.events {
			if testID == "" || ev.TestID == testID {
				events = append(events, ev)
			}
		}
	}

	errs := make([]ErrorEvent, 0, len(defaultTracker.errors))
	if defaultTracker.errorFull {
		for i := defaultTracker.errorPos; i < len(defaultTracker.errors); i++ {
			er := defaultTracker.errors[i]
			if testID == "" || er.TestID == testID {
				errs = append(errs, er)
			}
		}
		for i := 0; i < defaultTracker.errorPos; i++ {
			er := defaultTracker.errors[i]
			if testID == "" || er.TestID == testID {
				errs = append(errs, er)
			}
		}
	} else {
		for _, er := range defaultTracker.errors {
			if testID == "" || er.TestID == testID {
				errs = append(errs, er)
			}
		}
	}

	streamDrops := defaultTracker.streamDropped.Load()
	return &Snapshot{
		Enabled:             defaultTracker.enabled.Load(),
		TestID:              testID,
		Funcs:               funcs,
		Edges:               edges,
		Events:              events,
		Errors:              errs,
		DroppedEvents:       streamDrops,
		EvictedEvents:       defaultTracker.evicted.Load(),
		StreamDroppedEvents: streamDrops,
	}
}

// Clear resets recorded edges, events, and errors while preserving static FuncMeta.
func Clear() {
	defaultTracker.mu.Lock()
	defaultTracker.edges = make(map[EdgeKey]*Edge)
	defaultTracker.events = nil
	defaultTracker.eventPos = 0
	defaultTracker.eventFull = false
	defaultTracker.errors = nil
	defaultTracker.errorPos = 0
	defaultTracker.errorFull = false
	defaultTracker.evicted.Store(0)
	defaultTracker.streamDropped.Store(0)
	defaultTracker.mu.Unlock()
}
