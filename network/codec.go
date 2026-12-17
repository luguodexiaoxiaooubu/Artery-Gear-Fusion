package network

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"server/pb"
)

// TCPPacket represents an 8-byte framed packet
type TCPPacket struct {
	MsgID      int32
	BodyLength int32
	BodyBytes  []byte
}

func encodeTCPPacketInto(dst []byte, msgID int32, body []byte) []byte {
	need := 8 + len(body)
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	binary.BigEndian.PutUint32(dst[0:4], uint32(msgID))
	binary.BigEndian.PutUint32(dst[4:8], uint32(len(body)))
	copy(dst[8:], body)
	return dst
}

// EncodeTCPPacket encodes a message into 8-byte big-endian framing
func EncodeTCPPacket(msgID int32, body []byte) []byte {
	return encodeTCPPacketInto(make([]byte, 8+len(body)), msgID, body)
}

// ReadTCPPacket reads one 8-byte framed packet from a reader up to the 10MB protocol cap.
func ReadTCPPacket(r io.Reader) (*TCPPacket, error) {
	return ReadTCPPacketWithLimit(r, 10*1024*1024)
}

// ReadTCPPacketWithLimit reads one 8-byte framed packet from r, enforcing maxBodyBytes
// and growing the allocation incrementally so a forged header cannot trigger an upfront multi-MB OOM.
func ReadTCPPacketWithLimit(r io.Reader, maxBodyBytes int32) (*TCPPacket, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}

	msgID := int32(binary.BigEndian.Uint32(header[0:4]))
	bodyLen := int32(binary.BigEndian.Uint32(header[4:8]))
	if bodyLen < 0 || bodyLen > maxBodyBytes {
		return nil, fmt.Errorf("invalid body length: %d (max %d)", bodyLen, maxBodyBytes)
	}

	var body []byte
	if bodyLen > 0 {
		const chunkCap = tcpReadChunkSize
		if bodyLen <= chunkCap {
			body = make([]byte, bodyLen)
			if _, err := io.ReadFull(r, body); err != nil {
				return nil, err
			}
		} else {
			body = make([]byte, 0, chunkCap)
			bp := acquireReadChunkBuf()
			defer releaseReadChunkBuf(bp)
			buf := *bp
			remaining := int(bodyLen)
			for remaining > 0 {
				toRead := chunkCap
				if remaining < toRead {
					toRead = remaining
				}
				n, err := io.ReadFull(r, buf[:toRead])
				if n > 0 {
					body = append(body, buf[:n]...)
					remaining -= n
				}
				if err != nil {
					return nil, err
				}
			}
		}
	} else {
		body = []byte{}
	}

	return &TCPPacket{
		MsgID:      msgID,
		BodyLength: bodyLen,
		BodyBytes:  body,
	}, nil
}

// HTTPRequestBody represents parsed client binary request
type HTTPRequestBody struct {
	TotalSignBlockLength int32
	MainSignLength       int32
	MainSign             string
	InFlightSigns        []string
	Timestamp            int64
	Platform             string
	Account              string
	Token                string
	Sign                 string
	MsgID                int32
	BodyLength           int32
	BodyBytes            []byte
}

func readHTTPFieldBytes(data []byte, offset *int, field string) ([]byte, uint32, error) {
	if len(data)-*offset < 4 {
		return nil, 0, fmt.Errorf("data too short for %s length", field)
	}
	n := binary.BigEndian.Uint32(data[*offset : *offset+4])
	*offset += 4
	if uint64(n) > uint64(len(data)-*offset) {
		return nil, 0, fmt.Errorf("data too short for %s: expected %d bytes", field, n)
	}
	if n == 0 {
		return nil, 0, nil
	}
	b := data[*offset : *offset+int(n)]
	*offset += int(n)
	return b, n, nil
}

// DecodeHTTPRequest decodes client binary request body
// Replace DecodeHTTPRequest in server/network/codec.go
func DecodeHTTPRequest(data []byte) (*HTTPRequestBody, error) {
	if len(data) < 8 {
		return nil, fmt.Errorf("data too short: %d bytes", len(data))
	}

	offset := 0
	totalSignBlockLenU := binary.BigEndian.Uint32(data[offset : offset+4])
	offset += 4
	if uint64(totalSignBlockLenU) > uint64(len(data)-offset) {
		return nil, fmt.Errorf("totalSignBlockLen out of bounds: %d", totalSignBlockLenU)
	}

	// The sign block has mainSignLen (4B) + mainSign (mainSignLen bytes) + other signs
	mainSignLenU := binary.BigEndian.Uint32(data[offset : offset+4])
	offset += 4
	if mainSignLenU > totalSignBlockLenU {
		return nil, fmt.Errorf("mainSignLen (%d) exceeds totalSignBlockLen (%d)", mainSignLenU, totalSignBlockLenU)
	}
	if uint64(mainSignLenU) > uint64(len(data)-offset) {
		return nil, fmt.Errorf("data too short for mainSign: expected %d bytes", mainSignLenU)
	}

	mainSign := ""
	if mainSignLenU > 0 {
		mainSign = string(data[offset : offset+int(mainSignLenU)])
		offset += int(mainSignLenU)
	}

	var inFlightSigns []string
	// If there are additional in-flight signs before timestamp:
	// We know timestamp is an 8-byte int64. Since platform follows timestamp with 4-byte length,
	// we can check if remaining sign block bytes exist.

	// 5. Timestamp (8B int64)
	if len(data)-offset < 8 {
		return nil, fmt.Errorf("data too short for timestamp: offset=%d len=%d", offset, len(data))
	}
	timestamp := int64(binary.BigEndian.Uint64(data[offset : offset+8]))
	offset += 8

	// 6. PlatformLength & Platform
	platformBytes, _, err := readHTTPFieldBytes(data, &offset, "platform")
	if err != nil {
		return nil, err
	}
	platform := string(platformBytes)

	// 8. AccountLength & Account
	accountBytes, _, err := readHTTPFieldBytes(data, &offset, "account")
	if err != nil {
		return nil, err
	}
	account := string(accountBytes)

	// 10. TokenLength & Token
	tokenBytes, _, err := readHTTPFieldBytes(data, &offset, "token")
	if err != nil {
		return nil, err
	}
	token := string(tokenBytes)

	// 12. SignLength & Sign
	signBytes, _, err := readHTTPFieldBytes(data, &offset, "sign")
	if err != nil {
		return nil, err
	}
	sign := string(signBytes)

	// 14. MsgID (4B int32)
	if len(data)-offset < 4 {
		return nil, fmt.Errorf("data too short for msgId")
	}
	msgID := int32(binary.BigEndian.Uint32(data[offset : offset+4]))
	offset += 4

	// 15. BodyLength & BodyBytes
	bodyBytes, bodyLenU, err := readHTTPFieldBytes(data, &offset, "bodyBytes")
	if err != nil {
		return nil, err
	}

	return &HTTPRequestBody{
		TotalSignBlockLength: int32(totalSignBlockLenU),
		MainSignLength:       int32(mainSignLenU),
		MainSign:             mainSign,
		InFlightSigns:        inFlightSigns,
		Timestamp:            timestamp,
		Platform:             platform,
		Account:              account,
		Token:                token,
		Sign:                 sign,
		MsgID:                msgID,
		BodyLength:           int32(bodyLenU),
		BodyBytes:            bodyBytes,
	}, nil
}

func httpSignSecret() string {
	return strings.TrimSpace(os.Getenv("AGF_HTTP_SIGN_SECRET"))
}

func calcSignDigestWithSecret(timestamp int64, platform, account string, msgID int32, token, secret string) [md5.Size]byte {
	var stack [256]byte
	raw := stack[:0]
	raw = strconv.AppendInt(raw, timestamp, 10)
	raw = append(raw, "_ag_"...)
	raw = append(raw, platform...)
	raw = append(raw, '_')
	raw = append(raw, account...)
	raw = append(raw, '_')
	raw = strconv.AppendInt(raw, int64(msgID), 10)
	raw = append(raw, '_')
	raw = append(raw, token...)
	if secret != "" {
		raw = append(raw, '_')
		raw = append(raw, secret...)
	}
	return md5.Sum(raw)
}

func calcSignDigest(timestamp int64, platform, account string, msgID int32, token string) [md5.Size]byte {
	return calcSignDigestWithSecret(timestamp, platform, account, msgID, token, httpSignSecret())
}

func verifyHTTPRequestSign(got string, timestamp int64, platform, account string, msgID int32, token string) bool {
	if len(got) != hex.EncodedLen(md5.Size) {
		return false
	}
	h := calcSignDigest(timestamp, platform, account, msgID, token)
	var hexBuf [32]byte
	hex.Encode(hexBuf[:], h[:])
	var gotBuf [32]byte
	copy(gotBuf[:], got)
	return subtle.ConstantTimeCompare(hexBuf[:], gotBuf[:]) == 1
}

// CalcSignWithSecret calculates the HTTP request MD5 signature using an optional extra secret.
// When secret is empty, the format matches the stock client public "_ag_" salt identically.
func CalcSignWithSecret(timestamp int64, platform, account string, msgID int32, token, secret string) string {
	h := calcSignDigestWithSecret(timestamp, platform, account, msgID, token, secret)
	var hexBuf [32]byte
	hex.Encode(hexBuf[:], h[:])
	return string(hexBuf[:])
}

// CalcSign calculates the client MD5 signature (honoring AGF_HTTP_SIGN_SECRET when set).
func CalcSign(timestamp int64, platform, account string, msgID int32, token string) string {
	return CalcSignWithSecret(timestamp, platform, account, msgID, token, httpSignSecret())
}

// EncodeHTTPResponse encodes a main RPC response packet and optional trailing push messages.
// Layout:
// 4B: signBlockLen (0)
// 1B: zipFlag (0)
// 4B: initialPushLen (BigEndian)
// X B: initialPushBytes (PushMsg2Client, if initialPushLen > 0)
// 4B: mainMsgID (BigEndian)
// 4B: mainMsgLen (BigEndian)
// N B: mainMsgBody
// 4B: trailingPushLen (BigEndian)
// M B: trailingPushBytes (PushMsg2Client, if trailingPushLen > 0)
func EncodeHTTPResponse(mainMsgID int32, mainMsgBody []byte, pushMsg *pb.PushMsg2Client) ([]byte, error) {
	return EncodeHTTPResponseWithInitial(mainMsgID, mainMsgBody, nil, pushMsg)
}

func httpResponseSizes(mainMsgBody []byte, initialPush, trailingPush *pb.PushMsg2Client) (totalLen, initialLen, trailingLen int, hasInitial, hasTrailing bool) {
	hasInitial = initialPush != nil && len(initialPush.PushBodys) > 0
	hasTrailing = trailingPush != nil && len(trailingPush.PushBodys) > 0
	if hasInitial {
		initialLen = proto.Size(initialPush)
	}
	if hasTrailing {
		trailingLen = proto.Size(trailingPush)
	}
	totalLen = 4 + 1 + 4 + initialLen + 4 + 4 + len(mainMsgBody) + 4 + trailingLen
	return totalLen, initialLen, trailingLen, hasInitial, hasTrailing
}

func appendHTTPResponseWithInitial(
	buf []byte,
	mainMsgID int32,
	mainMsgBody []byte,
	initialPush, trailingPush *pb.PushMsg2Client,
	initialLen, trailingLen int,
	hasInitial, hasTrailing bool,
) ([]byte, error) {
	// 1. signBlockLen = 0 (4B), 2. zipFlag = 0 (1B)
	buf = append(buf, 0, 0, 0, 0, 0)

	// 3. initialPushLen + initialPushBytes
	buf = binary.BigEndian.AppendUint32(buf, uint32(initialLen))
	if hasInitial {
		start := len(buf)
		var err error
		buf, err = proto.MarshalOptions{}.MarshalAppend(buf, initialPush)
		if err != nil {
			return nil, err
		}
		binary.BigEndian.PutUint32(buf[start-4:start], uint32(len(buf)-start))
	}

	// 4. mainMsgID, 5. mainMsgLen, 6. mainMsgBody
	buf = binary.BigEndian.AppendUint32(buf, uint32(mainMsgID))
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(mainMsgBody)))
	if len(mainMsgBody) > 0 {
		buf = append(buf, mainMsgBody...)
	}

	// 7. trailingPushLen + 8. trailingPushBytes
	buf = binary.BigEndian.AppendUint32(buf, uint32(trailingLen))
	if hasTrailing {
		start := len(buf)
		var err error
		buf, err = proto.MarshalOptions{}.MarshalAppend(buf, trailingPush)
		if err != nil {
			return nil, err
		}
		binary.BigEndian.PutUint32(buf[start-4:start], uint32(len(buf)-start))
	}

	return buf, nil
}

// EncodeHTTPResponseWithInitial 在普通响应之外多带一个 initialPush 队列。
//
// 客户端按 initialPush → 主回包 → trailingPush 的顺序消费。2012 DisplayPush
// 必须走 initialPush：章节结算的 2010 主包回调里会同步 RefreshSectionGrid，
// 晚于主包到达的 display 表来不及影响这一次刷新。
func EncodeHTTPResponseWithInitial(mainMsgID int32, mainMsgBody []byte, initialPush, trailingPush *pb.PushMsg2Client) ([]byte, error) {
	totalLen, initialLen, trailingLen, hasInitial, hasTrailing := httpResponseSizes(mainMsgBody, initialPush, trailingPush)
	buf := make([]byte, 0, totalLen)
	return appendHTTPResponseWithInitial(buf, mainMsgID, mainMsgBody, initialPush, trailingPush, initialLen, trailingLen, hasInitial, hasTrailing)
}

// EncodeHTTPRequest encodes a client request for testing
func EncodeHTTPRequest(timestamp int64, platform, account, token string, msgID int32, bodyBytes []byte) []byte {
	sign := CalcSign(timestamp, platform, account, msgID, token)
	const signPrefix = "4_100001"
	mainSignLen := len(signPrefix) + len(sign)
	totalLen := 4 + 4 + mainSignLen + 8 + 4 + len(platform) + 4 + len(account) + 4 + len(token) + 4 + len(sign) + 4 + 4 + len(bodyBytes)
	buf := make([]byte, 0, totalLen)

	// 1. TotalSignBlockLength (4B) + mainSignLen (4B) + mainSign
	buf = binary.BigEndian.AppendUint32(buf, uint32(mainSignLen))
	buf = binary.BigEndian.AppendUint32(buf, uint32(mainSignLen))
	buf = append(buf, signPrefix...)
	buf = append(buf, sign...)

	// Timestamp (8B)
	buf = binary.BigEndian.AppendUint64(buf, uint64(timestamp))

	// Platform
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(platform)))
	buf = append(buf, platform...)

	// Account
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(account)))
	buf = append(buf, account...)

	// Token
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(token)))
	buf = append(buf, token...)

	// Sign
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(sign)))
	buf = append(buf, sign...)

	// MsgID
	buf = binary.BigEndian.AppendUint32(buf, uint32(msgID))

	// BodyLength & BodyBytes
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(bodyBytes)))
	buf = append(buf, bodyBytes...)

	return buf
}

// DecodeHTTPResponse decodes binary response from server into a unified PushMsg2Client for testing
func DecodeHTTPResponse(data []byte) (*pb.PushMsg2Client, error) {
	if len(data) < 9 {
		return nil, fmt.Errorf("response data too short: %d bytes", len(data))
	}
	offset := 0
	signBlockLenU := binary.BigEndian.Uint32(data[offset : offset+4])
	offset += 4
	if uint64(signBlockLenU) > uint64(len(data)-offset) || len(data)-(offset+int(signBlockLenU)) < 5 {
		return nil, fmt.Errorf("response header truncated: signBlockLen=%d len=%d", signBlockLenU, len(data))
	}
	offset += int(signBlockLenU)

	zipFlag := data[offset]
	offset += 1
	_ = zipFlag

	initialPushLenU := binary.BigEndian.Uint32(data[offset : offset+4])
	offset += 4

	pushMsg := &pb.PushMsg2Client{
		PushBodys: []*pb.PushBody{},
	}

	if initialPushLenU > 0 {
		if uint64(initialPushLenU) > uint64(len(data)-offset) {
			return nil, fmt.Errorf("data too short for initial push: expected %d, got %d", uint64(offset)+uint64(initialPushLenU), len(data))
		}
		initPush := &pb.PushMsg2Client{}
		if err := proto.Unmarshal(data[offset:offset+int(initialPushLenU)], initPush); err == nil {
			pushMsg.PushBodys = append(pushMsg.PushBodys, initPush.PushBodys...)
		}
		offset += int(initialPushLenU)
	}

	// Check if mainMsg exists
	if len(data)-offset >= 8 {
		mainMsgID := int32(binary.BigEndian.Uint32(data[offset : offset+4]))
		offset += 4
		mainMsgLenU := binary.BigEndian.Uint32(data[offset : offset+4])
		offset += 4

		if mainMsgLenU > 0 && uint64(mainMsgLenU) <= uint64(len(data)-offset) {
			mainBody := data[offset : offset+int(mainMsgLenU)]
			offset += int(mainMsgLenU)
			pushMsg.PushBodys = append(pushMsg.PushBodys, &pb.PushBody{
				Header:    proto.Int32(mainMsgID),
				BodyBytes: mainBody,
			})
		}
	}

	// Check if trailingPush exists
	if len(data)-offset >= 4 {
		trailingPushLenU := binary.BigEndian.Uint32(data[offset : offset+4])
		offset += 4
		if trailingPushLenU > 0 && uint64(trailingPushLenU) <= uint64(len(data)-offset) {
			trailingPush := &pb.PushMsg2Client{}
			if err := proto.Unmarshal(data[offset:offset+int(trailingPushLenU)], trailingPush); err == nil {
				pushMsg.PushBodys = append(pushMsg.PushBodys, trailingPush.PushBodys...)
			}
		}
	}

	return pushMsg, nil
}
