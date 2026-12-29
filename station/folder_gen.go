// Code generated from compute-station 1.6.7 Go metadata by wire.py. DO NOT EDIT.
package station

import "time"

type Entry struct {
	Name  string    `json:"name"`
	Dir   bool      `json:"dir,omitempty"`
	Size  int64     `json:"size,omitempty"`
	MTime time.Time `json:"mtime"`
	Other bool      `json:"other,omitempty"`
}

type PathReq struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty"`
}

type MoveReq struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type LsReply struct {
	Path      string  `json:"path"`
	Dir       bool    `json:"dir"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated,omitempty"`
}

type RmReply struct {
	Removed int64 `json:"removed"`
}

type DuReply struct {
	Path      string `json:"path"`
	Files     int64  `json:"files"`
	Dirs      int64  `json:"dirs"`
	Bytes     int64  `json:"bytes"`
	Truncated bool   `json:"truncated,omitempty"`
}

type PutRecord struct {
	V      int      `json:"v"`
	Tool   string   `json:"tool,omitempty"`
	Path   string   `json:"path"`
	Size   int64    `json:"size"`
	Sha256 string   `json:"sha256"`
	Chunk  int      `json:"chunk"`
	Done   [][2]int `json:"done"`
}

type HashEntry struct {
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"`
	Sha256 string `json:"sha256"`
	Added  int64  `json:"added"`
	Path   string `json:"path,omitempty"`
}

type JobInfo struct {
	ID      string `json:"id"`
	Task    string `json:"task"`
	State   string `json:"state"`
	Step    string `json:"step,omitempty"`
	Message string `json:"message,omitempty"`
	TaskResult
}

type TaskResult struct {
	Checksum *ArchiveDigest   `json:"checksum,omitempty"`
	Unpacked *UnpackedArchive `json:"unpacked,omitempty"`
	Loudness *LoudnessResult  `json:"loudness,omitempty"`
	CSV      *CSVOverview     `json:"csv,omitempty"`
	Stats    *CSVStats        `json:"stats,omitempty"`
	Query    *CSVQuery        `json:"query,omitempty"`
	Video    *VideoInfo       `json:"video,omitempty"`
	Frame    *VideoFrame      `json:"frame,omitempty"`
	Output   *OutputFile      `json:"output,omitempty"`
	Script   *ScriptResult    `json:"script,omitempty"`
	finish   func(bool) error
	note     string
}

type ArchiveDigest struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type OutputFile struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

type UnpackedArchive struct {
	Path  string `json:"path"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type CSVOverview struct {
	Rows    int64    `json:"rows"`
	Columns []string `json:"columns"`
}

type CSVStats struct {
	Rows    int64            `json:"rows"`
	Columns []CSVColumnStats `json:"columns"`
}

type CSVColumnStats struct {
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Nulls    *string `json:"nulls"`
	Distinct int64   `json:"distinct"`
	Min      *string `json:"min"`
	Max      *string `json:"max"`
	Avg      *string `json:"avg"`
}

type CSVQuery struct {
	Rows    int64       `json:"rows"`
	Columns []string    `json:"columns"`
	Preview [][]*string `json:"preview"`
}

type ScriptResult struct {
	Exit      int     `json:"exit"`
	Error     string  `json:"error,omitempty"`
	Stdout    string  `json:"stdout"`
	Stderr    string  `json:"stderr"`
	Truncated bool    `json:"truncated,omitempty"`
	Written   int64   `json:"written"`
	Seconds   float64 `json:"seconds"`
}

type VideoInfo struct {
	DurationMS int64  `json:"duration_ms"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Codec      string `json:"codec"`
}

type VideoFrame struct {
	Path   string `json:"path"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type LoudnessResult struct {
	InputLUFS  float64 `json:"input_lufs"`
	OutputLUFS float64 `json:"output_lufs"`
	InputDBTP  float64 `json:"input_dbtp"`
	OutputDBTP float64 `json:"output_dbtp"`
}

type ScriptCommand struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
}
