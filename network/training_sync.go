package network

import (
	"net"

	"google.golang.org/protobuf/proto"
	"server/handler"
	"server/pb"
)

// UIExperienceCtrl rereads the point balance and locks during the claim
// callback. Both must be current before the main response is dispatched.
func (g *HTTPGateway) appendTrainingClaimSync(call *httpCall, uid int32, before PlayerDelta) {
	if call.initialPushes == nil {
		call.initialPushes = &pb.PushMsg2Client{}
	}
	g.appendPlayerDelta(call.initialPushes, uid, before)
	if g.experienceHandler != nil {
		appendTrainingTree(call, call.initialPushes, g.experienceHandler.BuildExperiencePush(uid))
	}
}

func appendTrainingTree(call *httpCall, dst *pb.PushMsg2Client, body []byte) {
	if len(body) == 0 || dst == nil {
		return
	}
	id := int32(pb.CmdEnum_CmdEnum_ExperiencePush)
	for _, list := range []*pb.PushMsg2Client{call.initialPushes, call.trailingPushes} {
		for _, b := range list.GetPushBodys() {
			if b.GetHeader() == id {
				return
			}
		}
	}
	dst.PushBodys = append(dst.PushBodys, &pb.PushBody{Header: proto.Int32(id), BodyBytes: body})
}

// 10002/2003 already send the full tree. Claims are pre-response, and offline
// report delivery (6029/2009) is handled even if all writes predated the request.
// Never scan tasks for heartbeats, battle turns, chat, or queries.
func trainingScopeForCommand(cmd int32) handler.TrainingScope {
	const rewards = handler.TrainingRoster | handler.TrainingEquip
	switch cmd {
	case 2010, 2011, 2013, 16001: // story, spire, sweep, mop-up
		return handler.TrainingPVE | rewards
	case 4006, 4009, 4010, 4014, 4023, 4046, 4047: // enhance/consume/sell/make/compose/cast
		return handler.TrainingEquip
	case 4001, 4002, 4013, 4015, 4016, 4028, 4029, 4036:
		return handler.TrainingRoster
	case 4004, 4027:
		return handler.TrainingSkill
	case 7002, 7007, 7008, 7009:
		return handler.TrainingDraw | handler.TrainingRoster
	case 13002:
		return handler.TrainingExercise
	case 14001, 14002, 14003, 14005, 14006, 14012, 14013:
		return handler.TrainingHome
	case 2007, 3002, 3014, 4033, 7003, 8002, 8008, 8014, 10022, 10033, 11002, 12005, 12007, 12019, 17029, 270003, 310008:
		return rewards
	}
	return 0
}

func (g *HTTPGateway) appendTrainingProgress(call *httpCall) {
	if call.trainingBefore == nil {
		return
	}
	body := g.experienceHandler.ChangedTrainingPush(call.funcOpenUID, call.trainingBefore)
	if len(body) == 0 {
		return
	}
	if call.trailingPushes == nil {
		call.trailingPushes = &pb.PushMsg2Client{}
	}
	appendTrainingTree(call, call.trailingPushes, body)
}

func (s *TCPServer) pushTrainingProgress(conn net.Conn, state *tcpConnState, uid int32, before *handler.TrainingWatch) {
	if before == nil || state == nil || state.uid != uid || state.serverType == 5 {
		return
	}
	if body := s.experienceHandler.ChangedTrainingPush(uid, before); len(body) > 0 {
		writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_ExperiencePush), body)
	}
}
