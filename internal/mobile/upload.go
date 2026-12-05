package mobile

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	pb "longarm/proto/longarm/v1"
)

// Files from the phone to a worker (docs/mobile.md): an image for the
// terminal (its path pasted - Claude Code and Copilot CLI take an image by
// its path), a file sent from the desktop view (to Downloads). The page
// posts the bytes; the core writes them with the worker's Files.Write -
// the path relative to the home of the account the worker's file service
// acts as (with per-user isolation the caller's own: the account its
// sessions run as) - and answers the file's absolute path there.

// maxUpload bounds one file (the page's bytes are held while they go).
const maxUpload = 256 << 20

// uploadPath checks a path the page asks for: relative, no "..", no
// drive or root (the worker resolves it below the account's home).
func uploadPath(p string) (string, error) {
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || strings.Contains(p, ":") {
		return "", errors.New("a path below the home folder, as dir/name")
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return "", errors.New("a path below the home folder, without ..")
	}
	return c, nil
}

// upload: POST /mapi/upload?worker=W&path=P, the body the file.
func (c *Core) upload(w http.ResponseWriter, r *http.Request) {
	worker := r.URL.Query().Get("worker")
	p, err := uploadPath(r.URL.Query().Get("path"))
	if worker == "" || err != nil {
		http.Error(w, fmt.Sprintf("bad request: worker and path: %v", err), http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxUpload+1))
	if err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(data) > maxUpload {
		http.Error(w, fmt.Sprintf("larger than %d MB", maxUpload>>20), http.StatusRequestEntityTooLarge)
		return
	}
	hub := c.selected()
	cn, err := c.conn(r.Context(), hub, worker)
	if err != nil {
		httpError(w, err)
		return
	}
	st, err := cn.Files().Write(r.Context())
	if err != nil {
		c.forget(hub, worker, err)
		httpError(w, err)
		return
	}
	sum := sha256.Sum256(data)
	if err := st.Send(&pb.FileWriteRequest{Msg: &pb.FileWriteRequest_Header{Header: &pb.FileWriteHeader{Path: p, Size: int64(len(data)), Sha256: sum[:]}}}); err != nil {
		httpError(w, err)
		return
	}
	for off := 0; off < len(data); off += 256 << 10 {
		end := min(off+256<<10, len(data))
		if err := st.Send(&pb.FileWriteRequest{Msg: &pb.FileWriteRequest_Data{Data: data[off:end]}}); err != nil {
			break // the error comes with CloseAndRecv
		}
	}
	res, err := st.CloseAndRecv()
	if err != nil {
		httpError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": res.GetAbsPath(), "size": res.GetSize()})
}
