package desktopsvc

import (
	"context"
	"errors"
	"log/slog"

	"longarm/internal/rdesk"
	"longarm/internal/screen"
	pb "longarm/proto/longarm/v1"
)

// agentServer is RemoteDesktop for longarmd, which decided who may use it
// (the pipe's DACL on Windows, the socket's private directory and peer
// check on macOS decided which processes may ask).
type agentServer struct {
	pb.UnimplementedRemoteDesktopServer
	log *slog.Logger
}

func (a *agentServer) Displays(context.Context, *pb.DesktopDisplaysRequest) (*pb.DesktopDisplaysResponse, error) {
	out := &pb.DesktopDisplaysResponse{NativeReason: screen.Available(), Codecs: rdesk.Codecs()}
	ds, err := screen.Displays()
	if err != nil && out.NativeReason == "" {
		out.NativeReason = err.Error()
	}
	for _, d := range ds {
		out.Displays = append(out.Displays, &pb.DesktopDisplay{Index: int32(d.Index), Name: d.Name,
			X: int32(d.X), Y: int32(d.Y), Width: int32(d.W), Height: int32(d.H)})
	}
	return out, nil
}

func (a *agentServer) Stream(st pb.RemoteDesktop_StreamServer) error {
	first, err := st.Recv()
	if err != nil {
		return err
	}
	if first.GetStart() == nil {
		return errors.New("the first message must be start")
	}
	return rdesk.Serve(st, first.GetStart(), a.log)
}
