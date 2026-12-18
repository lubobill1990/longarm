package desktopsvc

import (
	"context"
	"errors"
	"log/slog"

	"longarm/internal/rdesk"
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
	// (a machine without a screen that can make the viewer one counts as
	// able to show its desktop)
	return rdesk.Host{Log: a.log}.Displays(), nil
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
