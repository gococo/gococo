package analyze

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gococo/gococo/flow"
)

// Options controls what data sources and filters `gococo analyze` uses.
type Options struct {
	SSEPath   string
	FlowPath  string
	CovPath   string
	PkgFilter string // optional substring filter (e.g. "internal/proxy")
	TopN      int    // max items per section (default 15)
}

// ErrorPattern summarizes a normalized error returned by an instrumented function.
type ErrorPattern struct {
	FuncName      string `json:"func_name"`
	Pattern       string `json:"pattern"`
	Count         int    `json:"count"`
	ForegroundCnt int    `json:"foreground_count"`
	BackgroundCnt int    `json:"background_count"`
	DoubleWrapped bool   `json:"double_wrapped,omitempty"`
}

// FileCoverageStat summarizes coverage for a single source file.
type FileCoverageStat struct {
	File        string  `json:"file"`
	Covered     int64   `json:"covered_stmts"`
	Total       int64   `json:"total_stmts"`
	Uncovered   int64   `json:"uncovered_stmts"`
	CoveragePct float64 `json:"coverage_pct"`
	FlowHits    int     `json:"flow_hits,omitempty"` // number of functions in this file observed in execution flow
}

// Report contains tracing-blind and pprof-blind diagnostic findings mined from
// gococo execution flow and statement coverage.
type Report struct {
	// Context propagation & background interference
	TotalEvents       int64   `json:"total_events"`
	ForegroundEvents  int64   `json:"foreground_events"`
	BackgroundEvents  int64   `json:"background_events"`
	BackgroundPct     float64 `json:"background_pct"`
	DistinctTraces    int     `json:"distinct_traces"`
	TotalErrors       int64   `json:"total_errors"`
	BackgroundErrors  int64   `json:"background_errors"`

	// 1. Tracing-blind silent / swallowed / double-wrapped error origins
	TopErrors          []ErrorPattern `json:"top_errors"`
	DoubleWrappedErrs  []ErrorPattern `json:"double_wrapped_errors,omitempty"`

	// 2. Overall coverage & 0%-coverage feature blind spots (invisible to tracing & pprof)
	TotalStmts        int64              `json:"total_stmts"`
	CoveredStmts      int64              `json:"covered_stmts"`
	OverallCovPct     float64            `json:"overall_cov_pct"`
	ZeroCoverageFiles []FileCoverageStat `json:"zero_coverage_files,omitempty"`

	// 3. Hit-but-Bailed files (cross-join of flow + coverage: entered but <25% covered)
	HitButBailedFiles []FileCoverageStat `json:"hit_but_bailed_files,omitempty"`
}

var (
	reCollection = regexp.MustCompile(`\[collection=[^\]]+\]`)
	reAlias      = regexp.MustCompile(`\[alias=[^\]]+\]`)
	rePartition  = regexp.MustCompile(`\[partition=[^\]]+\]`)
	reLongID     = regexp.MustCompile(`\b\d{6,}\b`)
)

func normalizeError(msg string) string {
	msg = reCollection.ReplaceAllString(msg, "[collection=<NAME>]")
	msg = reAlias.ReplaceAllString(msg, "[alias=<NAME>]")
	msg = rePartition.ReplaceAllString(msg, "[partition=<NAME>]")
	msg = reLongID.ReplaceAllString(msg, "<ID>")
	if len(msg) > 140 {
		msg = msg[:140] + "..."
	}
	return msg
}

// detectDoubleWrap checks whether an error string repeats a ": "-delimited prefix phrase,
// e.g. "child stream 0 Recv failed: child stream 0 Recv failed: ...".
func detectDoubleWrap(msg string) bool {
	parts := strings.Split(msg, ": ")
	if len(parts) < 2 {
		return false
	}
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if len(p) < 8 {
			continue
		}
		if seen[p] {
			return true
		}
		seen[p] = true
	}
	return false
}

// Run executes the offline analysis over SSE / flow / coverage artifacts.
func Run(opts Options) (*Report, error) {
	if opts.TopN <= 0 {
		opts.TopN = 15
	}
	rep := &Report{}

	type errKey struct {
		fn  string
		pat string
	}
	errMap := make(map[errKey]*ErrorPattern)
	traces := make(map[string]struct{})
	// Track executed packages/files from flow metadata/events for cross-join with coverage.
	executedFuncNames := make(map[string]struct{})

	recordErrorEvent := func(fnName, errMsg, tid string) {
		rep.TotalErrors++
		if tid == "" {
			rep.BackgroundErrors++
		}
		pat := normalizeError(errMsg)
		k := errKey{fn: fnName, pat: pat}
		ep, ok := errMap[k]
		if !ok {
			ep = &ErrorPattern{
				FuncName:      fnName,
				Pattern:       pat,
				DoubleWrapped: detectDoubleWrap(errMsg),
			}
			errMap[k] = ep
		}
		ep.Count++
		if tid == "" {
			ep.BackgroundCnt++
		} else {
			ep.ForegroundCnt++
		}
	}

	// 1. Ingest SSE stream (gzip or plain text, supports both batch & single modes).
	if opts.SSEPath != "" {
		if err := parseSSEFile(opts.SSEPath, func(ev flow.Event) {
			rep.TotalEvents++
			if ev.TestID == "" {
				rep.BackgroundEvents++
			} else {
				rep.ForegroundEvents++
				traces[ev.TestID] = struct{}{}
			}
			if ev.CalleeName != "" {
				executedFuncNames[ev.CalleeName] = struct{}{}
			}
			if ev.Type == "error" {
				recordErrorEvent(ev.CalleeName, ev.Error, ev.TestID)
			}
		}); err != nil {
			return nil, fmt.Errorf("parse SSE %s: %w", opts.SSEPath, err)
		}
	} else if opts.FlowPath != "" {
		// Fallback to /gococo/flow snapshot JSON if no SSE dump provided.
		data, err := os.ReadFile(opts.FlowPath)
		if err != nil {
			return nil, fmt.Errorf("read flow snapshot %s: %w", opts.FlowPath, err)
		}
		var snap flow.Snapshot
		if err := json.Unmarshal(data, &snap); err != nil {
			return nil, fmt.Errorf("decode flow snapshot: %w", err)
		}
		for _, e := range snap.Edges {
			if e.TestID != "" {
				traces[e.TestID] = struct{}{}
				rep.ForegroundEvents += int64(e.Count) * 2
			} else {
				rep.BackgroundEvents += int64(e.Count) * 2
			}
			rep.TotalEvents += int64(e.Count) * 2
			if e.CalleeName != "" {
				executedFuncNames[e.CalleeName] = struct{}{}
			}
		}
		for _, er := range snap.Errors {
			recordErrorEvent(er.FuncName, er.Error, er.TestID)
		}
	}

	rep.DistinctTraces = len(traces)
	if rep.TotalEvents > 0 {
		rep.BackgroundPct = float64(rep.BackgroundEvents) * 100.0 / float64(rep.TotalEvents)
	}

	// Sort error patterns.
	allErrs := make([]ErrorPattern, 0, len(errMap))
	for _, ep := range errMap {
		if opts.PkgFilter != "" && !strings.Contains(ep.FuncName, opts.PkgFilter) {
			continue
		}
		allErrs = append(allErrs, *ep)
		if ep.DoubleWrapped {
			rep.DoubleWrappedErrs = append(rep.DoubleWrappedErrs, *ep)
		}
	}
	sort.Slice(allErrs, func(i, j int) bool {
		if allErrs[i].Count != allErrs[j].Count {
			return allErrs[i].Count > allErrs[j].Count
		}
		return allErrs[i].FuncName < allErrs[j].FuncName
	})
	if len(allErrs) > opts.TopN {
		rep.TopErrors = allErrs[:opts.TopN]
	} else {
		rep.TopErrors = allErrs
	}
	sort.Slice(rep.DoubleWrappedErrs, func(i, j int) bool {
		return rep.DoubleWrappedErrs[i].Count > rep.DoubleWrappedErrs[j].Count
	})
	if len(rep.DoubleWrappedErrs) > opts.TopN {
		rep.DoubleWrappedErrs = rep.DoubleWrappedErrs[:opts.TopN]
	}

	// 2. Ingest coverage profile & cross-join with flow.
	if opts.CovPath != "" {
		if err := analyzeCoverage(opts.CovPath, opts.PkgFilter, opts.TopN, executedFuncNames, rep); err != nil {
			return nil, fmt.Errorf("parse coverage %s: %w", opts.CovPath, err)
		}
	}

	return rep, nil
}

func parseSSEFile(path string, onEvent func(flow.Event)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 256*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimSpace(line[6:])
		if payload == "" {
			continue
		}
		if payload[0] == '[' {
			var batch []flow.Event
			if err := json.Unmarshal([]byte(payload), &batch); err == nil {
				for _, ev := range batch {
					onEvent(ev)
				}
			}
		} else if payload[0] == '{' {
			var ev flow.Event
			if err := json.Unmarshal([]byte(payload), &ev); err == nil {
				onEvent(ev)
			}
		}
	}
	return scanner.Err()
}

func analyzeCoverage(covPath, pkgFilter string, topN int, executedFuncs map[string]struct{}, rep *Report) error {
	f, err := os.Open(covPath)
	if err != nil {
		return err
	}
	defer f.Close()

	// Build package -> hit count map from executedFuncs for cross-join.
	pkgFlowHits := make(map[string]int)
	for fn := range executedFuncs {
		if idx := strings.LastIndex(fn, "/"); idx > 0 {
			// strip ".FuncName" after last "/"
			rest := fn[idx+1:]
			if dot := strings.IndexByte(rest, '.'); dot > 0 {
				pkg := fn[:idx+1+dot]
				pkgFlowHits[pkg]++
			}
		}
	}

	files := make(map[string]*FileCoverageStat)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 3 {
			continue
		}
		colon := strings.IndexByte(parts[0], ':')
		if colon <= 0 {
			continue
		}
		fname := parts[0][:colon]
		stmts, err1 := strconv.ParseInt(parts[1], 10, 64)
		cnt, err2 := strconv.ParseInt(parts[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}

		rep.TotalStmts += stmts
		if cnt > 0 {
			rep.CoveredStmts += stmts
		}

		if pkgFilter != "" && !strings.Contains(fname, pkgFilter) {
			continue
		}
		// Skip mock / generated test helpers from feature blind-spot lists.
		lower := strings.ToLower(fname)
		if strings.Contains(lower, "mock_") || strings.HasSuffix(lower, ".pb.go") {
			continue
		}

		st, ok := files[fname]
		if !ok {
			st = &FileCoverageStat{File: fname}
			files[fname] = st
		}
		st.Total += stmts
		if cnt > 0 {
			st.Covered += stmts
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}

	if rep.TotalStmts > 0 {
		rep.OverallCovPct = float64(rep.CoveredStmts) * 100.0 / float64(rep.TotalStmts)
	}

	var zeroFiles []FileCoverageStat
	var bailedFiles []FileCoverageStat

	for _, st := range files {
		st.Uncovered = st.Total - st.Covered
		if st.Total > 0 {
			st.CoveragePct = float64(st.Covered) * 100.0 / float64(st.Total)
		}
		if idx := strings.LastIndex(st.File, "/"); idx > 0 {
			st.FlowHits = pkgFlowHits[st.File[:idx]]
		}

		if st.Covered == 0 && st.Total >= 50 {
			zeroFiles = append(zeroFiles, *st)
		} else if st.Covered > 0 && st.Total >= 100 && st.CoveragePct < 25.0 {
			bailedFiles = append(bailedFiles, *st)
		}
	}

	sort.Slice(zeroFiles, func(i, j int) bool {
		return zeroFiles[i].Total > zeroFiles[j].Total
	})
	if len(zeroFiles) > topN {
		zeroFiles = zeroFiles[:topN]
	}
	rep.ZeroCoverageFiles = zeroFiles

	sort.Slice(bailedFiles, func(i, j int) bool {
		return bailedFiles[i].Uncovered > bailedFiles[j].Uncovered
	})
	if len(bailedFiles) > topN {
		bailedFiles = bailedFiles[:topN]
	}
	rep.HitButBailedFiles = bailedFiles
	return nil
}

// RenderMarkdown formats the Report as a concise Markdown diagnostic summary focused on
// findings that neither pprof nor OTel Tracing can easily surface.
func RenderMarkdown(r *Report) string {
	var b strings.Builder
	b.WriteString("# gococo White-Box E2E Diagnostic Report\n\n")

	b.WriteString("## 1. Context Propagation & Background Interference\n")
	fmt.Fprintf(&b, "- **Total Flow Events**: %d (Foreground with Trace/TestID: %d, Background/Untagged: %d / %.1f%%)\n",
		r.TotalEvents, r.ForegroundEvents, r.BackgroundEvents, r.BackgroundPct)
	fmt.Fprintf(&b, "- **Distinct Trace/Test IDs**: %d\n", r.DistinctTraces)
	fmt.Fprintf(&b, "- **Captured Internal Errors (`err != nil`)**: %d (Background/Swallowed: %d)\n\n",
		r.TotalErrors, r.BackgroundErrors)

	if len(r.DoubleWrappedErrs) > 0 {
		b.WriteString("## 2. Suspected Error Double-Wrapping Bugs\n")
		for _, ep := range r.DoubleWrappedErrs {
			fmt.Fprintf(&b, "- **[%dx]** `%s` -> `%s`\n", ep.Count, ep.FuncName, ep.Pattern)
		}
		b.WriteString("\n")
	}

	if len(r.TopErrors) > 0 {
		b.WriteString("## 3. Top Silent / Internal Error Origins (Tracing-Blind)\n")
		b.WriteString("| Count | FG / BG | Function | Normalized Error |\n")
		b.WriteString("| :---: | :---: | :--- | :--- |\n")
		for _, ep := range r.TopErrors {
			fmt.Fprintf(&b, "| %d | %d / %d | `%s` | `%s` |\n",
				ep.Count, ep.ForegroundCnt, ep.BackgroundCnt, ep.FuncName, strings.ReplaceAll(ep.Pattern, "|", "\\|"))
		}
		b.WriteString("\n")
	}

	if r.TotalStmts > 0 {
		fmt.Fprintf(&b, "## 4. Coverage Blind Spots (Overall: %d/%d = %.2f%%)\n\n",
			r.CoveredStmts, r.TotalStmts, r.OverallCovPct)

		if len(r.ZeroCoverageFiles) > 0 {
			b.WriteString("### 4.1 0%-Coverage Feature Files (Completely Invisible to Tracing & pprof)\n")
			b.WriteString("| Statements | File |\n")
			b.WriteString("| :---: | :--- |\n")
			for _, f := range r.ZeroCoverageFiles {
				fmt.Fprintf(&b, "| %d | `%s` |\n", f.Total, f.File)
			}
			b.WriteString("\n")
		}

		if len(r.HitButBailedFiles) > 0 {
			b.WriteString("### 4.2 Hit-but-Bailed Files (<25% Coverage — Prime AI Test-Generation Targets)\n")
			b.WriteString("| Uncovered Stmts | Coverage | File |\n")
			b.WriteString("| :---: | :---: | :--- |\n")
			for _, f := range r.HitButBailedFiles {
				fmt.Fprintf(&b, "| %d | %.1f%% (%d/%d) | `%s` |\n",
					f.Uncovered, f.CoveragePct, f.Covered, f.Total, f.File)
			}
			b.WriteString("\n")
		}
	}

	return b.String()
}
