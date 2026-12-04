package main

// longarm cp between two hubs (docs/multi-hub.md): `cp w1@home:a w2@work:b`.
// The workers trust different CAs and never talk to each other, so the
// copy goes through this machine: every file streams from the source
// worker's Files.Read into the target worker's Files.Write, a chunk at a
// time (nothing is held beyond it). The target verifies the sha256 and
// keeps a broken-off file as <file>.lapart; the next try resumes from it
// when its sha256 matches the source's prefix.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"longarm/internal/client"
	pb "longarm/proto/longarm/v1"
)

// copyAcrossHubs copies srcArg ("<worker>:<path>" of hub sourceHub) to
// dstArg (of the command's hub, s).
func copyAcrossHubs(ctx context.Context, s *session, srcArg, dstArg string, force bool) error {
	ss, err := openSessionIn(client.HubDir(baseConfigDir, sourceHub), false)
	if err != nil {
		return fmt.Errorf("hub %s: %w", sourceHub, err)
	}
	defer ss.close()
	sw, sp, sok := splitRemote(ss.cfg, srcArg)
	dw, dp, dok := splitRemote(s.cfg, dstArg)
	if !sok || !dok {
		return usagef("cp between hubs copies between workers: longarm cp <worker>@<hub>:<path> <worker>@<hub>:<path>")
	}
	src, err := ss.conn(sw)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := s.conn(dw)
	if err != nil {
		return err
	}
	defer dst.Close()
	root, err := remoteStat(ctx, src, sp, false, 0, false)
	if err != nil {
		return fmt.Errorf("%s@%s:%s: %s", sw, sourceHub, sp, grpcMessage(err))
	}
	if !root.Exists {
		return notFoundf("%s@%s:%s: no such file or directory", sw, sourceHub, sp)
	}
	size := root.Size
	if root.IsDir {
		size = remoteTreeSize(ctx, src.Files(), root.AbsPath)
	}
	// through this machine: both legs count; the slower one guards
	if err := guardTransfer(ss.cfg.Dir, "cp", sw, "local", size, string(src.Path().Kind), force); err != nil {
		return err
	}
	if err := guardTransfer(s.cfg.Dir, "cp", "local", dw, size, string(dst.Path().Kind), force); err != nil {
		return err
	}
	target, err := relayTarget(ctx, dst, dw, dp, root.AbsPath)
	if err != nil {
		return err
	}
	start := time.Now()
	var st transferStats
	if root.IsDir {
		err = relayDir(ctx, src, root.AbsPath, dst, target, &st)
	} else {
		err = relayFile(ctx, src, root.AbsPath, dst, target, root, &st)
	}
	if err != nil {
		return fmt.Errorf("copy %s@%s:%s to %s:%s: %w", sw, sourceHub, sp, dw, target, err)
	}
	fmt.Fprintf(os.Stderr, "copied %s@%s:%s to %s:%s through this machine: %d file(s), %s in %s",
		sw, sourceHub, root.AbsPath, dw, target, st.files, humanSize(st.bytes), time.Since(start).Round(time.Millisecond))
	if st.skipped > 0 {
		fmt.Fprintf(os.Stderr, ", %d up to date", st.skipped)
	}
	fmt.Fprintln(os.Stderr)
	return nil
}

// relayTarget is copyTarget for a target connection: into an existing
// directory (or a path ending in a separator) by the source's name.
func relayTarget(ctx context.Context, dst *client.Conn, dw, p, srcAbs string) (string, error) {
	into := len(p) > 0 && (p[len(p)-1] == '/' || p[len(p)-1] == '\\')
	if !into {
		fi, err := dst.Files().Stat(ctx, &pb.FileStatRequest{Path: p})
		if err != nil {
			return "", fmt.Errorf("%s:%s: %s", dw, p, grpcMessage(err))
		}
		into = fi.Exists && fi.IsDir
	}
	if !into {
		return p, nil
	}
	return intoTarget(p, srcAbs), nil
}

// relayDir copies the tree srcDir of src to dstDir of dst (symlinks are
// not copied, as with longarm get).
func relayDir(ctx context.Context, src *client.Conn, srcDir string, dst *client.Conn, dstDir string, st *transferStats) error {
	list, err := src.Files().List(ctx, &pb.FileListRequest{Path: srcDir})
	if err != nil {
		return err
	}
	if _, err := dst.Files().Mkdir(ctx, &pb.MkdirRequest{Path: dstDir}); err != nil {
		return err
	}
	for _, e := range list.Entries {
		target := path.Join(dstDir, e.Path)
		switch {
		case e.IsSymlink:
			fmt.Fprintf(os.Stderr, "longarm: skipping symlink %s\n", e.Path)
		case e.IsDir:
			if _, err := dst.Files().Mkdir(ctx, &pb.MkdirRequest{Path: target}); err != nil {
				return err
			}
		default:
			if err := relayFile(ctx, src, path.Join(list.AbsPath, e.Path), dst, target, e, st); err != nil {
				return err
			}
		}
	}
	return nil
}

// relayFile streams one file from src to dst: skipped when dst has the
// same content, resumed from a verified dst <file>.lapart.
func relayFile(ctx context.Context, src *client.Conn, srcPath string, dst *client.Conn, dstPath string, info *pb.FileInfo, st *transferStats) error {
	full, err := remoteStat(ctx, src, srcPath, false, 0, true)
	if err != nil {
		return err
	}
	if cur, err := remoteStat(ctx, dst, dstPath, false, 0, true); err != nil {
		return err
	} else if cur.Exists && !cur.IsDir && cur.Size == full.Size && bytes.Equal(cur.Sha256, full.Sha256) {
		st.skipped++
		return nil
	}
	return client.Retry(ctx, 10*time.Minute, notifier(dst.Worker.Name), func(ctx context.Context, progress func()) error {
		var offset int64
		if part, err := remoteStat(ctx, dst, dstPath, true, 0, true); err != nil {
			return err
		} else if part.Exists && part.Size > 0 && part.Size <= full.Size {
			if pre, err := remoteStat(ctx, src, srcPath, false, part.Size, true); err == nil && bytes.Equal(pre.Sha256, part.Sha256) {
				offset = part.Size
				fmt.Fprintf(os.Stderr, "longarm: resuming %s at %s\n", dstPath, humanSize(offset))
			}
		}
		rst, err := src.Files().Read(ctx, &pb.FileReadRequest{Path: srcPath, Offset: offset})
		if err != nil {
			return err
		}
		wst, err := dst.Files().Write(ctx)
		if err != nil {
			return err
		}
		hdr := &pb.FileWriteHeader{Path: dstPath, Offset: offset, Size: full.Size, Sha256: full.Sha256, Mode: info.Mode, Mtime: info.Mtime}
		if err := wst.Send(&pb.FileWriteRequest{Msg: &pb.FileWriteRequest_Header{Header: hdr}}); err != nil {
			_, rerr := wst.CloseAndRecv()
			return firstErr(rerr, err)
		}
		got := offset
		for {
			ch, err := rst.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				wst.CloseSend()
				return err
			}
			if ch.Offset != got {
				wst.CloseSend()
				return status.Errorf(codes.DataLoss, "unexpected offset %d (want %d)", ch.Offset, got)
			}
			if err := wst.Send(&pb.FileWriteRequest{Msg: &pb.FileWriteRequest_Data{Data: ch.Data}}); err != nil {
				_, cerr := wst.CloseAndRecv()
				return firstErr(cerr, err)
			}
			got += int64(len(ch.Data))
			progress()
		}
		if _, err := wst.CloseAndRecv(); err != nil {
			return err
		}
		st.files++
		st.bytes += got - offset
		return nil
	})
}
