package rex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// BlockRef names one terminal block.
type BlockRef struct {
	SessionID string
	BlockID   string
}

// ReadSet selects the reads ReadBlocks takes of each block.
type ReadSet uint8

const (
	ReadCapture ReadSet = 1 << iota // Capture
	ReadProcess                     // BlockProcess
	ReadStatus                      // ProgramStatus
	ReadTitle                       // BlockTitle
)

// readBlocksScript runs inside one `rex do` client and reads every target through the server API, so many blocks cost
// one Rex client instead of one each. `format` with trim is what `rex capture --trim` prints, less its final newline.
// A failed read is returned as its error text; the script itself never fails on one block. The blocks of a session it
// cannot attach to are left out, to be read on their own.
const readBlocksScript = `local a = rex.args
local attached, out = {}, {}
for i, t in ipairs(a.targets) do
  if attached[t.s] == nil then
    local _, e = rex.call("session.attach", {session_id = t.s})
    attached[t.s] = (e == nil)
  end
  if attached[t.s] then
    local r = {i = i}
    local function read(key, method, args)
      local v, e = rex.call("block.method", {session_id = t.s, block_id = t.b, method = method, args = args})
      if v ~= nil then r[key] = v else r[key .. "e"] = tostring(e) end
    end
    if a.capture then read("c", "format", {format = "text", trim = true}) end
    if a.process then read("p", "process") end
    if a.status then read("s", "program_status") end
    if a.title then read("t", "title") end
    out[#out + 1] = r
  end
end
return out`

// readBlocksChunk is the most blocks one `rex do` reads, so that one reply stays well below Rex's message limits even
// when every screen holds a long scrollback.
const readBlocksChunk = 32

// BlockReads holds reads of many blocks taken together by ReadBlocks. A Client given them with WithReads answers
// Capture, BlockProcess, ProgramStatus and BlockTitle from them, and reads a block on its own, as before, when they
// lack it: the batch failed, left the block out, or Rex failed that one read for a reason other than a missing block.
type BlockReads struct {
	captures map[BlockRef]blockRead[string]
	process  map[BlockRef]blockRead[*BlockProcessInfo]
	status   map[BlockRef]blockRead[[]ProgramStatusRecord]
	titles   map[BlockRef]blockRead[string]
}

type blockRead[T any] struct {
	value T
	err   error // only Rex's answer that the block does not exist
}

func capturesOf(r *BlockReads) map[BlockRef]blockRead[string]              { return r.captures }
func processOf(r *BlockReads) map[BlockRef]blockRead[*BlockProcessInfo]    { return r.process }
func statusOf(r *BlockReads) map[BlockRef]blockRead[[]ProgramStatusRecord] { return r.status }
func titlesOf(r *BlockReads) map[BlockRef]blockRead[string]                { return r.titles }

func lookup[T any](reads *BlockReads, m func(*BlockReads) map[BlockRef]blockRead[T], sessionID, blockID string) (T, error, bool) {
	var zero T
	if reads == nil {
		return zero, nil, false
	}
	r, ok := m(reads)[BlockRef{SessionID: sessionID, BlockID: blockID}]
	if !ok {
		return zero, nil, false
	}
	return r.value, r.err, true
}

// WithReads returns a copy of the Client that answers block reads from reads first. A nil reads reads every block on
// its own.
func (c *Client) WithReads(reads *BlockReads) *Client {
	cp := *c
	cp.reads = reads
	return &cp
}

type batchTarget struct {
	S string `json:"s"`
	B string `json:"b"`
}

// ReadBlocks takes the reads in set of every block in refs, with one Rex client for each readBlocksChunk blocks. The
// result is never nil. err reports a client that failed; its blocks are left out of the result.
func (c *Client) ReadBlocks(ctx context.Context, refs []BlockRef, set ReadSet) (*BlockReads, error) {
	reads := &BlockReads{
		captures: map[BlockRef]blockRead[string]{},
		process:  map[BlockRef]blockRead[*BlockProcessInfo]{},
		status:   map[BlockRef]blockRead[[]ProgramStatusRecord]{},
		titles:   map[BlockRef]blockRead[string]{},
	}
	seen := map[BlockRef]bool{}
	var targets []batchTarget
	for _, r := range refs {
		if r.SessionID == "" || r.BlockID == "" || seen[r] {
			continue
		}
		seen[r] = true
		targets = append(targets, batchTarget{S: r.SessionID, B: r.BlockID})
	}
	if set == 0 {
		return reads, nil
	}
	var firstErr error
	for start := 0; start < len(targets); start += readBlocksChunk {
		if err := c.readChunk(ctx, targets[start:min(start+readBlocksChunk, len(targets))], set, reads); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return reads, firstErr
}

func (c *Client) readChunk(ctx context.Context, targets []batchTarget, set ReadSet, reads *BlockReads) error {
	in, err := json.Marshal(struct {
		Targets []batchTarget `json:"targets"`
		Capture bool          `json:"capture"`
		Process bool          `json:"process"`
		Status  bool          `json:"status"`
		Title   bool          `json:"title"`
	}{targets, set&ReadCapture != 0, set&ReadProcess != 0, set&ReadStatus != 0, set&ReadTitle != 0})
	if err != nil {
		return err
	}
	out, err := c.Exec(ctx, in, c.Bin, "do", "-e", readBlocksScript, "--args", "-", "--json")
	if err != nil {
		// The CLI error names every argument; keep the script out of the log.
		return fmt.Errorf("rex batched read of %d blocks: %s", len(targets), strings.ReplaceAll(err.Error(), readBlocksScript, "<script>"))
	}
	var results []struct {
		I int `json:"i"`
		C *struct {
			Content *string `json:"content"`
		} `json:"c"`
		CE string            `json:"ce"`
		P  *BlockProcessInfo `json:"p"`
		PE string            `json:"pe"`
		S  *struct {
			Records json.RawMessage `json:"records"`
		} `json:"s"`
		SE string `json:"se"`
		T  *struct {
			Title string `json:"title"`
		} `json:"t"`
		TE string `json:"te"`
	}
	if trimmed := bytes.TrimSpace(out); !bytes.Equal(trimmed, []byte("{}")) { // Lua returns an empty list as {}
		if err := json.Unmarshal(out, &results); err != nil {
			return fmt.Errorf("parse rex batched read: %w", err)
		}
	}
	for _, r := range results {
		if r.I < 1 || r.I > len(targets) {
			continue
		}
		ref := BlockRef{SessionID: targets[r.I-1].S, BlockID: targets[r.I-1].B}
		switch {
		case r.C != nil && r.C.Content != nil:
			screen := *r.C.Content
			if !strings.HasSuffix(screen, "\n") {
				screen += "\n" // `rex capture` always ends its output with a newline
			}
			reads.captures[ref] = blockRead[string]{value: screen}
		case missingBlock(r.CE):
			reads.captures[ref] = blockRead[string]{err: missingBlockErr("capture", ref, r.CE)}
		}
		switch {
		case r.P != nil:
			reads.process[ref] = blockRead[*BlockProcessInfo]{value: r.P}
		case missingBlock(r.PE):
			reads.process[ref] = blockRead[*BlockProcessInfo]{err: missingBlockErr("process", ref, r.PE)}
		}
		switch {
		case r.S != nil:
			if records, err := parseRecords(r.S.Records); err == nil {
				reads.status[ref] = blockRead[[]ProgramStatusRecord]{value: records}
			}
		case missingBlock(r.SE):
			reads.status[ref] = blockRead[[]ProgramStatusRecord]{err: missingBlockErr("program_status", ref, r.SE)}
		}
		switch {
		case r.T != nil:
			reads.titles[ref] = blockRead[string]{value: r.T.Title}
		case missingBlock(r.TE):
			reads.titles[ref] = blockRead[string]{err: missingBlockErr("title", ref, r.TE)}
		}
	}
	return nil
}

// missingBlock reports whether a batched read failed because Rex has no such block ("block not found: <id> (status=404
// code=not_found)"). That answer stands for the block: reading it again on its own would only get the same answer.
// Any other failure, a missing method or session among them, is left for a read of its own.
func missingBlock(errText string) bool {
	return strings.Contains(errText, "block not found") && strings.Contains(errText, "code=not_found")
}

func missingBlockErr(method string, ref BlockRef, errText string) error {
	// IsBlockNotFound recognizes this as it does the CLI's own "not found" error.
	return errors.New("rex batched " + method + " of " + ref.BlockID + ": " + errText)
}

// parseRecords decodes program_status records. Lua returns an empty list as {}.
func parseRecords(raw json.RawMessage) ([]ProgramStatusRecord, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return []ProgramStatusRecord{}, nil
	}
	var records []ProgramStatusRecord
	if err := json.Unmarshal(trimmed, &records); err != nil {
		return nil, err
	}
	return records, nil
}
