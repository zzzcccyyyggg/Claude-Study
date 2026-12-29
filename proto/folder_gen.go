// Code generated from compute-station 1.6.7 Go metadata by wire.py. DO NOT EDIT.
package proto

import "time"

type PutReq struct {
	Path   string  `json:"path"`
	Tool   string  `json:"tool,omitempty"`
	Size   int64   `json:"size"`
	Sha256 string  `json:"sha256"`
	Force  bool    `json:"force,omitempty"`
	Data   []uint8 `json:"data,omitempty"`
	Xfer   string  `json:"xfer,omitempty"`
}

type PutReply struct {
	Done  bool     `json:"done,omitempty"`
	Same  bool     `json:"same,omitempty"`
	From  string   `json:"from,omitempty"`
	Xfer  string   `json:"xfer,omitempty"`
	Conns int      `json:"conns,omitempty"`
	Chunk int      `json:"chunk,omitempty"`
	Have  [][2]int `json:"have,omitempty"`
	Z     []string `json:"z,omitempty"`
}

type GetReq struct {
	Path string `json:"path"`
	Max  int64  `json:"max,omitempty"`
	Free int64  `json:"free,omitempty"`
	Xfer string `json:"xfer,omitempty"`
}

type GetReply struct {
	Size   int64     `json:"size"`
	MTime  time.Time `json:"mtime"`
	Sha256 string    `json:"sha256,omitempty"`
	Data   []uint8   `json:"data,omitempty"`
	Xfer   string    `json:"xfer,omitempty"`
	Conns  int       `json:"conns,omitempty"`
	Chunk  int       `json:"chunk,omitempty"`
	Z      []string  `json:"z,omitempty"`
}

type ChunkHdr struct {
	I      int    `json:"i"`
	Sha256 string `json:"sha256,omitempty"`
	Z      string `json:"z,omitempty"`
	N      int    `json:"n,omitempty"`
}

type Progress struct {
	Done int64 `json:"done"`
}

type SumReply struct {
	Sha256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type SyncPut struct {
	Project string `json:"project"`
	ID      string `json:"id"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Xfer    string `json:"xfer"`
}

type VMPortRequest struct {
	Op   string `json:"op"`
	Port int    `json:"port,omitempty"`
}

type VMPortReply struct {
	Ports []int `json:"ports"`
}
