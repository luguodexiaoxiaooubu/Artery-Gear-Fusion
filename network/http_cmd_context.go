package network

import (
	"net/http"

	"log"

	"google.golang.org/protobuf/proto"
	"server/handler"
	"server/pb"
)

// httpCall 承载 handleAppInterface 里跨 case 共享的请求上下文与响应累加器。
//
// 切分前这 6 个变量 + 2 个闭包是 handleAppInterface 的局部量，207 个 case 直接
// 读写它们；case 体搬进各自的 serve 方法后，用本结构体逐字段承载，字段名与原
// 变量名一一对应（w/req/mainMsgID/mainMsgBody/trailingPushes/getInfoServedUID），
// 两个闭包改为方法（logBodyDecodeFail/appendFriendPushes），捕获关系不变：
// 仍指向同一次请求的 req 与同一个 trailingPushes。
type httpCall struct {
	// w 是本次 HTTP 响应写出目标（切分前为 handleAppInterface 的形参 w）。
	w http.ResponseWriter
	// rHost 记录本次 HTTP 请求的 Host 头（例如 192.168.1.19:40080），
	// 用于在未配置 AGF_PUBLIC_HOST 时回填同源可达的战斗 TCP / CDN 地址。
	rHost             string
	rRemoteAddr       string
	useLocalHTTPProxy bool
	// req 是解码后的请求（切分前为 DecodeHTTPRequest 的返回值 req）。
	req *HTTPRequestBody
	// mainMsgID 是主回包 CmdID（切分前为 var mainMsgID int32 = req.MsgID）。
	mainMsgID int32
	// mainMsgBody 是主回包已编码 body；nil 表示本 case 只回错误码或只发 push。
	mainMsgBody []byte
	// initialPushes 收集必须先于主回包下发的 push（HTTP initialPush 槽位）。
	// 2012 DisplayPush 必须走这里：客户端在 2010 回调里同步刷新章节图，
	// 晚于主包到达的 display 表来不及影响这一次刷新。
	initialPushes *pb.PushMsg2Client
	// trailingPushes 收集随主回包之后下发的 push（切分前在 switch 前初始化）。
	trailingPushes *pb.PushMsg2Client
	// getInfoServedUID 记录 10002 已服务的 uid，非 0 时在响应写出成功后登记。
	getInfoServedUID int32
	// funcOpenUID / beforeFuncIDs 记录请求前功能开放快照，finish 时差量补推 10023 FunctionPush。
	funcOpenUID          int32
	beforeFuncIDs        []int32
	trainingBefore       *handler.TrainingWatch
	uid                  int32
	lockedBucket         int
	errCode              int32
	errText              string
	gmOperationsDelivery *gmOperationDelivery
	gmRewardsDelivery    *gmRewardDelivery
}

// logBodyDecodeFail 协议解析失败时输出 msgId + body 长度 + body hex，
// 便于把客户端畸形/新字段帧与服务端 schema 差异对上号（例如 2003 曾出现
// "cannot parse invalid wire-format data"，仅凭错误串无法定位是哪个字节）。
//
// 逐字搬自 handleAppInterface 内的同名闭包（原闭包捕获 req，此处等价于捕获
//
//	call.req 指向的同一个 *HTTPRequestBody）。
func (c *httpCall) logBodyDecodeFail(what string, err error) {
	log.Printf("[HTTP] Failed to unmarshal %s: %v (msgId=%d bodyLen=%d bodyHex=% x)",
		what, err, c.req.MsgID, len(c.req.BodyBytes), c.req.BodyBytes)
}

// appendFriendPushes 把 handler 层产出的好友 push 追加进 trailingPushes。
// 逐字搬自 handleAppInterface 内的同名闭包（原闭包捕获 trailingPushes，
// 此处等价于捕获 call.trailingPushes 指向的同一个 *pb.PushMsg2Client）。
func (c *httpCall) appendFriendPushes(pushes []handler.FriendPush) {
	for _, p := range pushes {
		c.trailingPushes.PushBodys = append(c.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(p.Cmd)),
			BodyBytes: p.Body,
		})
	}
}
