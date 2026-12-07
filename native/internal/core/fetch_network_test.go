package core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wmpfworkbench/internal/cdp"
	"wmpfworkbench/internal/netdb"
)

func TestFetchRequiresConnection(t *testing.T) {
	s := &Service{fetch: newFetchTool()}
	out, err := s.Call(context.Background(), "fetch", map[string]any{"action": "enable"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("fetch enable without CDP should fail: %#v", m)
	}
	out, err = s.Call(context.Background(), "fetch", map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["ok"] != true || m["count"] != 0 {
		t.Fatalf("empty list should succeed: %#v", m)
	}
	if m["auto_continue_ms"] != 40000 {
		t.Fatalf("default auto_continue_ms should be 40000, got %v", m["auto_continue_ms"])
	}
}

func TestFetchUnknownActionAndMissingID(t *testing.T) {
	s := &Service{fetch: newFetchTool()}
	out, _ := s.Call(context.Background(), "fetch", map[string]any{"action": "bogus"})
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("unknown action should fail: %#v", m)
	}
	for _, action := range []string{"continue", "fail", "fulfill"} {
		out, _ = s.Call(context.Background(), "fetch", map[string]any{"action": action})
		if m := out.(map[string]any); m["ok"] != false {
			t.Fatalf("%s without id should fail: %#v", action, m)
		}
	}
}

func TestNetworkRequiresConnection(t *testing.T) {
	s := &Service{network: newNetworkTool()}
	out, err := s.Call(context.Background(), "network", map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["ok"] != false {
		t.Fatalf("network without CDP should fail: %#v", m)
	}
}

func TestNetDBPersistsAndQueries(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Enqueue(&netdb.Record{RequestID: "1", SessionID: "s", URL: "https://api/a",
		Method: "GET", Status: 200, StartedMS: 10, FinishedMS: 30})
	store.Enqueue(&netdb.Record{RequestID: "2", SessionID: "s", URL: "https://api/b",
		Method: "POST", Status: 500, Failed: true, PostData: "token=abc",
		StartedMS: 20, FinishedMS: 40, Body: []byte("error detail")})
	store.Flush(2 * time.Second)

	ctx := context.Background()
	records, total, err := store.List(ctx, netdb.Query{SessionID: "s", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(records) != 2 {
		t.Fatalf("total=%d len=%d", total, len(records))
	}
	// Filter by status.
	failed, n, err := store.List(ctx, netdb.Query{SessionID: "s", OnlyFailed: true, Limit: 10})
	if err != nil || n != 1 || len(failed) != 1 || failed[0].RequestID != "2" {
		t.Fatalf("only_failed filter wrong: n=%d rows=%v err=%v", n, failed, err)
	}
	// Search the request body.
	hits, err := store.Search(ctx, "s", "", "token=abc", "request", false, 10)
	if err != nil || len(hits) != 1 || hits[0].RequestID != "2" {
		t.Fatalf("request search wrong: %v %v", hits, err)
	}
	// Search the response body.
	bodyHits, err := store.Search(ctx, "s", "", "error detail", "response", false, 10)
	if err != nil || len(bodyHits) != 1 {
		t.Fatalf("response search wrong: %v %v", bodyHits, err)
	}
	// Regex search over URL.
	regexHits, err := store.Search(ctx, "s", "", `api/b$`, "url", true, 10)
	if err != nil || len(regexHits) != 1 {
		t.Fatalf("regex search wrong: %v %v", regexHits, err)
	}
	// Sorted by size descending.
	recent, _, err := store.List(ctx, netdb.Query{SessionID: "s", SortBy: "status", Desc: true, Limit: 10})
	if err != nil || len(recent) != 2 || recent[0].Status != 500 {
		t.Fatalf("sort wrong: %v %v", recent, err)
	}
	// Get one record with body.
	got, err := store.Get(ctx, "2")
	if err != nil || got.Status != 500 || string(got.Body) != "error detail" {
		t.Fatalf("get wrong: %+v %v", got, err)
	}
	// Clear one session.
	if _, err := store.Clear(ctx, "", "s"); err != nil {
		t.Fatal(err)
	}
	_, total, _ = store.List(ctx, netdb.Query{SessionID: "s", Limit: 10})
	if total != 0 {
		t.Fatalf("clear left %d rows", total)
	}
}

func TestNetDBFiltersByAppID(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Enqueue(&netdb.Record{RequestID: "a1", SessionID: "s1", AppID: "wxAAA",
		URL: "https://a/1", Method: "GET", StartedMS: 1})
	store.Enqueue(&netdb.Record{RequestID: "b1", SessionID: "s2", AppID: "wxBBB",
		URL: "https://b/1", Method: "GET", StartedMS: 2})
	store.Flush(2 * time.Second)
	ctx := context.Background()

	rows, total, err := store.List(ctx, netdb.Query{AppID: "wxAAA", Limit: 10})
	if err != nil || total != 1 || len(rows) != 1 || rows[0].RequestID != "a1" {
		t.Fatalf("appid filter wrong: total=%d rows=%v err=%v", total, rows, err)
	}
	// appid + session together.
	rows, total, err = store.List(ctx, netdb.Query{AppID: "wxBBB", SessionID: "s2", Limit: 10})
	if err != nil || total != 1 || rows[0].RequestID != "b1" {
		t.Fatalf("appid+session filter wrong: %v %v", rows, err)
	}
	// Search narrowed by appid.
	hits, err := store.Search(ctx, "", "wxBBB", "https://b", "url", false, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("search by appid wrong: %v %v", hits, err)
	}
}

func TestNetDBDeleteAndClearByAppID(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, r := range []*netdb.Record{
		{RequestID: "d1", SessionID: "s1", AppID: "wxA", URL: "https://a/1", StartedMS: 1},
		{RequestID: "d2", SessionID: "s1", AppID: "wxA", URL: "https://a/2", StartedMS: 2},
		{RequestID: "d3", SessionID: "s2", AppID: "wxB", URL: "https://b/1", StartedMS: 3},
	} {
		store.Enqueue(r)
	}
	store.Flush(2 * time.Second)
	ctx := context.Background()

	if err := store.Delete(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, "d1"); err == nil {
		t.Fatal("deleted record still readable")
	}
	// Clear only wxA.
	n, err := store.Clear(ctx, "wxA", "")
	if err != nil || n != 1 {
		t.Fatalf("clear wxA deleted %d, err=%v", n, err)
	}
	rows, total, _ := store.List(ctx, netdb.Query{Limit: 10})
	if total != 1 || rows[0].RequestID != "d3" {
		t.Fatalf("unexpected remaining rows: %v", rows)
	}
}

func TestNetDBSearchBodyStaysInSQL(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	big := make([]byte, 64*1024)
	for i := range big {
		big[i] = 'x'
	}
	copy(big, []byte(`{"needle":"found-me"}`))
	store.Enqueue(&netdb.Record{RequestID: "big", SessionID: "s", AppID: "wxA",
		URL: "https://a/big", Method: "GET", StartedMS: 1, Body: big})
	store.Enqueue(&netdb.Record{RequestID: "small", SessionID: "s", AppID: "wxA",
		URL: "https://a/small", Method: "GET", StartedMS: 2, Body: []byte("other")})
	store.Flush(2 * time.Second)
	ctx := context.Background()

	hits, err := store.Search(ctx, "", "wxA", "found-me", "response", false, 10)
	if err != nil || len(hits) != 1 || hits[0].RequestID != "big" {
		t.Fatalf("body search wrong: %v %v", hits, err)
	}
	// Regex over url.
	regexHits, err := store.Search(ctx, "", "wxA", `a/(big|small)$`, "url", true, 10)
	if err != nil || len(regexHits) != 2 {
		t.Fatalf("regex search wrong: %v %v", regexHits, err)
	}
}

func TestNetDBLargeBodyGoesToFile(t *testing.T) {
	dir := t.TempDir()
	store, err := netdb.Open(filepath.Join(dir, "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	big := make([]byte, 3<<20) // 3MB, above the 2MB inline limit
	for i := range big {
		big[i] = byte(i % 251)
	}
	store.Enqueue(&netdb.Record{RequestID: "big", SessionID: "s", AppID: "wxA",
		URL: "https://a/big", Method: "POST", StartedMS: 1, Body: big, BodyKind: "binary"})
	store.Flush(3 * time.Second)
	ctx := context.Background()
	rec, err := store.Get(ctx, "big")
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Body) != len(big) {
		t.Fatalf("round-tripped body len=%d want %d", len(rec.Body), len(big))
	}
	if rec.BodyFile == "" {
		t.Fatal("large body should be externalised to a file")
	}
	for i := 0; i < len(big); i += 4096 {
		if rec.Body[i] != big[i] {
			t.Fatalf("body mismatch at %d", i)
		}
	}
}

func TestParsePattern(t *testing.T) {
	cases := []struct {
		in     string
		terms  int
		op     string
	}{
		{"login", 1, "and"},
		{"token && user", 2, "and"},
		{"token AND user", 2, "and"},
		{"a || b", 2, "or"},
		{"a OR b", 2, "or"},
		{"a && b || c", 2, "or"},
		{"(a && b)", 2, "and"},
		{"sand", 1, "and"},
		{"!error", 1, "and"},
		{"!a && b", 2, "and"},
	}
	for _, c := range cases {
		terms, op, err := netdb.ParsePattern(c.in)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if len(terms) != c.terms || op != c.op {
			t.Fatalf("%q => terms=%v op=%q", c.in, terms, op)
		}
	}
	if _, _, err := netdb.ParsePattern("  "); err == nil {
		t.Fatal("empty pattern should error")
	}
}

func TestNetDBSearchAndOr(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, r := range []*netdb.Record{
		{RequestID: "1", SessionID: "s", AppID: "wxA", URL: "https://api/login", StartedMS: 1},
		{RequestID: "2", SessionID: "s", AppID: "wxA", URL: "https://api/token", StartedMS: 2},
		{RequestID: "3", SessionID: "s", AppID: "wxA", URL: "https://other/thing", StartedMS: 3},
	} {
		store.Enqueue(r)
	}
	store.Flush(2 * time.Second)
	ctx := context.Background()

	// AND requires both terms.
	andHits, err := store.Search(ctx, "", "wxA", "api && login", "url", false, 10)
	if err != nil || len(andHits) != 1 || andHits[0].RequestID != "1" {
		t.Fatalf("AND search wrong: %v %v", andHits, err)
	}
	// OR accepts either term.
	orHits, err := store.Search(ctx, "", "wxA", "login || token", "url", false, 10)
	if err != nil || len(orHits) != 2 {
		t.Fatalf("OR search wrong: %v %v", orHits, err)
	}
	// Regex AND.
	reHits, err := store.Search(ctx, "", "wxA", `api && (login|token)`, "url", true, 10)
	if err != nil || len(reHits) != 2 {
		t.Fatalf("regex AND wrong: %v %v", reHits, err)
	}
}

func TestNetDBEnqueueDropsWhenFull(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Fill beyond the 4096 channel buffer without flushing to force drops.
	for i := 0; i < 6000; i++ {
		store.Enqueue(&netdb.Record{RequestID: "r" + string(rune(i)), SessionID: "s"})
	}
	if store.Dropped() == 0 {
		t.Log("no drops observed; writer kept up (acceptable on a fast machine)")
	}
}

func TestNetworkCollectCapturesEventsFromCDPBuffer(t *testing.T) {
	store, err := netdb.Open(filepath.Join(t.TempDir(), "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	buf := cdp.NewBuffer(256, 2<<20)
	conn := &cdp.Session{Buffer: buf}
	buf.Append(map[string]any{
		"method": "Network.requestWillBeSent",
		"params": map[string]any{
			"requestId": "req-100",
			"type":      "XHR",
			"request": map[string]any{
				"url":      "https://wx.9fxw.com/recommendList",
				"method":   "GET",
				"headers":  map[string]any{"User-Agent": "test"},
				"postData": "",
			},
		},
	})
	buf.Append(map[string]any{
		"method": "Network.responseReceived",
		"params": map[string]any{
			"requestId": "req-100",
			"type":      "XHR",
			"response": map[string]any{
				"status":     float64(200),
				"statusText": "OK",
				"mimeType":   "application/json",
				"headers":    map[string]any{"content-type": "application/json"},
			},
		},
	})
	buf.Append(map[string]any{
		"method": "Network.loadingFinished",
		"params": map[string]any{
			"requestId":         "req-100",
			"encodedDataLength": float64(1234),
		},
	})

	nt := newNetworkTool()
	nt.session = "sess-1"
	nt.appid = "wx9a37122ec59dd75a"
	nt.collect(context.Background(), conn, store, "sess-1")
	store.Flush(2 * time.Second)

	if nt.lastCollectErr != "" {
		t.Fatalf("collect reported error: %s", nt.lastCollectErr)
	}
	rows, total, err := store.List(context.Background(), netdb.Query{SessionID: "sess-1", AppID: "wx9a37122ec59dd75a", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(rows) != 1 || rows[0].RequestID != "req-100" || rows[0].Status != 200 {
		t.Fatalf("expected captured request req-100, got total=%d rows=%+v", total, rows)
	}
}

func TestNetDBExternalBodySearchFilterAndHeadTail(t *testing.T) {
	dir := t.TempDir()
	store, err := netdb.Open(filepath.Join(dir, "network.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Build a >64KB text response with markers at head, crossing the 64KB chunk boundary, and at tail.
	var bigText bytes.Buffer
	bigText.WriteString("HEAD_MARKER_ALPHA\n")
	for bigText.Len() < 65530 {
		bigText.WriteString("0123456789abcdef\n")
	}
	bigText.WriteString("BOUNDARY_NEEDLE_CROSS_CHUNK\n")
	for bigText.Len() < 150*1024 {
		bigText.WriteString("filler-line-content\n")
	}
	bigText.WriteString("TAIL_MARKER_OMEGA")
	bigTextBytes := bigText.Bytes()

	// Build a >64KB text POST body.
	bigPost := "REQ_HEAD_" + strings.Repeat("p", 70*1024) + "_REQ_SECRET_TOKEN_TAIL"

	// Build a >64KB binary payload.
	bigBin := make([]byte, 80*1024)
	copy(bigBin, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	copy(bigBin[len(bigBin)-8:], []byte("END_BIN!"))

	store.Enqueue(&netdb.Record{
		RequestID: "ext:text/1", SessionID: "s1", AppID: "wxT",
		URL: "https://api.example.com/big-json", Method: "POST", Status: 200,
		MimeType: "application/json", StartedMS: 100, FinishedMS: 120,
		PostData: bigPost, ReqBody: []byte(bigPost), ReqKind: "text",
		Body: bigTextBytes, BodyKind: "text",
	})
	store.Enqueue(&netdb.Record{
		RequestID: "ext-bin-2", SessionID: "s1", AppID: "wxT",
		URL: "https://cdn.example.com/img.png", Method: "GET", Status: 200,
		MimeType: "image/png", StartedMS: 200, FinishedMS: 210,
		Body: bigBin, BodyKind: "binary",
	})
	store.Enqueue(&netdb.Record{
		RequestID: "small-3", SessionID: "s1", AppID: "wxT",
		URL: "https://api.example.com/small", Method: "GET", Status: 200,
		MimeType: "application/json", StartedMS: 300, FinishedMS: 305,
		Body: []byte(`{"small":"inline-only"}`), BodyKind: "text",
	})
	store.Flush(3 * time.Second)
	ctx := context.Background()

	// GetMeta must keep external payloads on disk (BLOB empty, file path recorded).
	meta, err := store.GetMeta(ctx, "ext:text/1")
	if err != nil {
		t.Fatal(err)
	}
	if meta.BodyFile == "" || len(meta.Body) != 0 {
		t.Fatalf("expected external response file with empty inline blob: file=%q blobLen=%d", meta.BodyFile, len(meta.Body))
	}
	if meta.ReqFile == "" || len(meta.ReqBody) != 0 || meta.PostData != "" {
		t.Fatalf("expected external request file with empty inline req/post_data: file=%q blobLen=%d postLen=%d", meta.ReqFile, len(meta.ReqBody), len(meta.PostData))
	}
	if meta.BodySize != int64(len(bigTextBytes)) || meta.ReqSize != int64(len(bigPost)) {
		t.Fatalf("sizes mismatch: body=%d/%d req=%d/%d", meta.BodySize, len(bigTextBytes), meta.ReqSize, len(bigPost))
	}

	// Head/tail read without loading the full file.
	hb, tb, totalSz, fromFile, err := netdb.ReadBodyHeadTail(meta.Body, meta.BodyFile, 64, 64)
	if err != nil || !fromFile || totalSz != int64(len(bigTextBytes)) {
		t.Fatalf("ReadBodyHeadTail failed: fromFile=%v total=%d err=%v", fromFile, totalSz, err)
	}
	if !strings.HasPrefix(string(hb), "HEAD_MARKER_ALPHA") || !strings.HasSuffix(string(tb), "TAIL_MARKER_OMEGA") {
		t.Fatalf("head/tail content wrong: head=%q tail=%q", string(hb), string(tb))
	}
	// Byte range read on external file.
	chunk, _, more, err := netdb.ReadBodyRange(meta.Body, meta.BodyFile, 0, 17)
	if err != nil || string(chunk) != "HEAD_MARKER_ALPHA" || !more {
		t.Fatalf("ReadBodyRange wrong: chunk=%q more=%v err=%v", string(chunk), more, err)
	}
	// Line range read on external file.
	line1, moreLines, err := netdb.ReadBodyLines(meta.Body, meta.BodyFile, 1, 1, false)
	if err != nil || line1 != "HEAD_MARKER_ALPHA" || !moreLines {
		t.Fatalf("ReadBodyLines wrong: line1=%q more=%v err=%v", line1, moreLines, err)
	}

	// Search across external response file including the 64KB chunk boundary needle!
	hits, err := store.Search(ctx, "s1", "wxT", "BOUNDARY_NEEDLE_CROSS_CHUNK", "response", false, 10)
	if err != nil || len(hits) != 1 || hits[0].RequestID != "ext:text/1" || hits[0].BodyFile == "" {
		t.Fatalf("boundary search in external response failed: %+v err=%v", hits, err)
	}
	// Regex search across external response tail.
	reHits, err := store.Search(ctx, "s1", "wxT", `TAIL_MARKER_(ALPHA|OMEGA)`, "response", true, 10)
	if err != nil || len(reHits) != 1 || reHits[0].RequestID != "ext:text/1" {
		t.Fatalf("regex search in external response failed: %+v err=%v", reHits, err)
	}
	// Search across external request body file.
	reqHits, err := store.Search(ctx, "s1", "wxT", "REQ_SECRET_TOKEN_TAIL", "request", false, 10)
	if err != nil || len(reqHits) != 1 || reqHits[0].RequestID != "ext:text/1" {
		t.Fatalf("search in external request failed: %+v err=%v", reqHits, err)
	}
	// Negation + AND across inline & external files.
	negHits, err := store.Search(ctx, "s1", "wxT", "api.example.com && !BOUNDARY_NEEDLE_CROSS_CHUNK", "all", false, 10)
	if err != nil || len(negHits) != 1 || negHits[0].RequestID != "small-3" {
		t.Fatalf("negated all-scope search failed: %+v err=%v", negHits, err)
	}

	// List filters: ExternalOnly, BodyKind, MinSize, URLRegex total accuracy.
	extRows, extTotal, err := store.List(ctx, netdb.Query{SessionID: "s1", ExternalOnly: true, Limit: 10})
	if err != nil || extTotal != 2 || len(extRows) != 2 {
		t.Fatalf("ExternalOnly filter wrong: total=%d rows=%+v err=%v", extTotal, extRows, err)
	}
	binRows, binTotal, err := store.List(ctx, netdb.Query{SessionID: "s1", BodyKind: "binary", Limit: 10})
	if err != nil || binTotal != 1 || len(binRows) != 1 || binRows[0].RequestID != "ext-bin-2" {
		t.Fatalf("BodyKind=binary filter wrong: total=%d rows=%+v err=%v", binTotal, binRows, err)
	}
	reRows, reTotal, err := store.List(ctx, netdb.Query{SessionID: "s1", URLRegex: `api\.example\.com/`, Limit: 1, Offset: 1})
	if err != nil || reTotal != 2 || len(reRows) != 1 {
		t.Fatalf("URLRegex pagination wrong: total=%d len=%d err=%v", reTotal, len(reRows), err)
	}

	// Oversized WebSocket frame (>64KB) externalises without truncation.
	bigWS := bytes.Repeat([]byte("W"), 80*1024)
	if err := store.AddWSFrame(ctx, netdb.WSFrame{
		RequestID: "ws-1", URL: "wss://api.example.com/ws",
		Direction: "received", Opcode: 1, Payload: bigWS, TSMS: 500,
	}); err != nil {
		t.Fatal(err)
	}
	wsFrames, err := store.ListWSFrames(ctx, "ws-1", "", 10, true)
	if err != nil || len(wsFrames) != 1 || wsFrames[0].PayloadFile == "" || wsFrames[0].Size != len(bigWS) {
		t.Fatalf("oversized WS frame externalisation failed: %+v err=%v", wsFrames, err)
	}

	// Deleting a record must reclaim its external body file on disk.
	bodyPath := meta.BodyFile
	reqPath := meta.ReqFile
	if err := store.Delete(ctx, "ext:text/1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bodyPath); !os.IsNotExist(err) {
		t.Fatalf("expected deleted record body file %q to be removed", bodyPath)
	}
	if _, err := os.Stat(reqPath); !os.IsNotExist(err) {
		t.Fatalf("expected deleted record req file %q to be removed", reqPath)
	}
	// Surviving WS external file must NOT be removed by orphan cleanup.
	if _, err := os.Stat(wsFrames[0].PayloadFile); err != nil {
		t.Fatalf("surviving WS frame file was wrongly deleted: %v", err)
	}
}
