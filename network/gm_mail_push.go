package network

import (
	"context"
	"log"
	"net"

	"server/gm"
	"server/pb"
)

type gmMailDelivery struct {
	uid     int32
	token   string
	mailID  int32
	seenIDs map[int32]struct{}
}

// GMNotifyMail returns a short-window transport summary. The legacy pending
// chat flag remains as a fallback when no authenticated live session exists.
func (s *TCPServer) GMNotifyMail(ctx context.Context, uid int32) gm.DeliveryResult {
	result := s.notifyGMLive(ctx, uid, gmPushMail)
	if result.Sent == 0 || result.Failed > 0 {
		s.armLegacyGMMail(uid)
	}
	log.Printf("[MAIL] action=notify_online targetUid=%d state=%s scheduled=%d sent=%d failed=%d pending=%d",
		uid, result.State, result.Scheduled, result.Sent, result.Failed, result.Pending)
	return result
}

func (s *TCPServer) armLegacyGMMail(uid int32) {
	if s == nil {
		return
	}
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if uid > 0 {
		if reg := s.chatConns[uid]; reg != nil {
			reg.gmMailPending = true
		}
		return
	}
	for _, reg := range s.chatConns {
		if reg != nil {
			reg.gmMailPending = true
		}
	}
}

func (s *TCPServer) pushGMMailOutcome(conn net.Conn, state *tcpConnState) gmPushOutcome {
	if s == nil || s.store == nil || s.playerHandler == nil ||
		conn == nil || state == nil || state.uid <= 0 || state.token == "" ||
		!gmTCPIdentityValid(s.store, state) || !s.store.LoginInfoServed(state.uid) {
		return gmPushOutcome{skipped: true}
	}
	push := s.playerHandler.BuildMailPush(state.uid)
	if len(push.Mails) == 0 {
		return gmPushOutcome{skipped: true}
	}
	var newestID int32
	currentIDs := make(map[int32]struct{}, len(push.Mails))
	for _, mail := range push.Mails {
		if mail != nil && mail.ID > 0 {
			currentIDs[mail.ID] = struct{}{}
			if mail.ID > newestID {
				newestID = mail.ID
			}
		}
	}
	if newestID <= 0 {
		return gmPushOutcome{skipped: true}
	}
	delivered := state.gmMailDelivery
	sameSession := delivered.uid == state.uid && delivered.token == state.token
	hasUnseen := !sameSession || newestID > delivered.mailID
	if !hasUnseen {
		for id := range currentIDs {
			if _, ok := delivered.seenIDs[id]; !ok {
				hasUnseen = true
				break
			}
		}
	}
	if !hasUnseen {
		return gmPushOutcome{skipped: true}
	}
	body, err := pb.MarshalMailPushRsp(push)
	if err != nil {
		log.Printf("[ERROR] [MAIL] action=live_push_marshal uid=%d err=%v", state.uid, err)
		return gmPushOutcome{failed: true}
	}
	outcome := gmPushOutcome{}
	if !writeGMWireFrame(conn, state, pb.CmdMailPush, body, &outcome) {
		return outcome
	}
	maxID := newestID
	if sameSession && delivered.mailID > maxID {
		maxID = delivered.mailID
	}
	state.gmMailDelivery = gmMailDelivery{
		uid:     state.uid,
		token:   state.token,
		mailID:  maxID,
		seenIDs: currentIDs,
	}
	log.Printf("[MAIL] action=live_push uid=%d serverType=%d mailCount=%d newestMailId=%d result=sent",
		state.uid, state.serverType, len(push.Mails), newestID)
	return outcome
}

func (s *TCPServer) pushPendingGMMail(conn net.Conn, state *tcpConnState) {
	if s == nil || state == nil || state.serverType != 3 || state.uid <= 0 {
		return
	}
	if !gmTCPIdentityValid(s.store, state) || !s.store.LoginInfoServed(state.uid) {
		return
	}
	s.chatMu.Lock()
	reg := s.chatConns[state.uid]
	pending := reg != nil && reg.conn == conn && reg.gmMailPending
	s.chatMu.Unlock()
	if !pending {
		return
	}
	outcome := s.pushGMMailOutcome(conn, state)
	if outcome.failed || (!outcome.sent && !outcome.skipped) {
		return
	}
	s.chatMu.Lock()
	if current := s.chatConns[state.uid]; current != nil && current.conn == conn {
		current.gmMailPending = false
	}
	s.chatMu.Unlock()
}
