package storage

// 本文件把 kv_docs 里「一个域整块 JSON」细化为可直接阅读的行单位：每个列表
// 实例、每个 map 键各占一行，值默认用两空格缩进 JSON（json.MarshalIndent），
// 因此在任意 SQLite 工具里打开 .db 即可逐行读装备、战姬、任务等存档内容。
// 设置环境变量 AGF_COMPACT_SAVE_JSON=1 时改为紧凑 JSON，以进一步压缩落盘字节与 CPU。
//
// dkey 语法：<parent>[/<idx>][/<child>]
//   - parent：域内主键（uid / 账号 / 频道），数字域写成十进制数字；
//   - idx：6 位零填充的列表内序号，列表顺序由它保证，不依赖元素主键；
//   - child：内层 map 的键；两层 map（MM 模式）再追加一层 grandchild。
//
// 读取侧同时兼容两种形态：不含 '/' 的 dkey 即旧整域行（值直接反序列化），
// 含 '/' 的 dkey 由 joinAcc 归并回同一份 JSON 再反序列化。旧库无需显式迁移，
// 下一次 Save 自然写成新形态。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"server/model"
)

const (
	dkeySep  = "/"
	idxWidth = 6
)

// rawKVRow holds a single (dkey, val) row bucketed by domain during single-scan DB load.
type rawKVRow struct {
	dkey string
	val  string
}

// splitMode 描述一个域的值在 kv_docs 中如何切行。值不可再分（标量、结构体、
// 未切分指针）时只落一行 <parent>，与 modeScalar 等价，故不另列 whole 模式。
type splitMode int

const (
	modeScalar splitMode = iota
	modeList
	modeMap
	modeMapMap
)

var (
	splitModeCache    sync.Map // reflect.Type -> splitMode
	elemKeyFieldCache sync.Map // reflect.Type -> [][]int

	indentBufPool = sync.Pool{
		New: func() any {
			return bytes.NewBuffer(make([]byte, 0, 1024))
		},
	}
)

// isCompactSaveJSON reports whether compact JSON encoding is enabled via AGF_COMPACT_SAVE_JSON.
func isCompactSaveJSON() bool {
	v := strings.TrimSpace(os.Getenv("AGF_COMPACT_SAVE_JSON"))
	return v == "1" || strings.EqualFold(v, "true")
}

// splitModeOf 按静态类型判定切行模式（指针一律穿透），按 reflect.Type 缓存结果。
func splitModeOf(v any) splitMode {
	t := reflect.TypeOf(v)
	if t == nil {
		return modeScalar
	}
	if cached, ok := splitModeCache.Load(t); ok {
		return cached.(splitMode)
	}
	orig := t
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	var m splitMode
	if t == nil {
		m = modeScalar
	} else {
		switch t.Kind() {
		case reflect.Slice, reflect.Array:
			m = modeList
		case reflect.Map:
			et := t.Elem()
			for et.Kind() == reflect.Ptr {
				et = et.Elem()
			}
			if et.Kind() == reflect.Map {
				m = modeMapMap
			} else {
				m = modeMap
			}
		default:
			m = modeScalar
		}
	}
	splitModeCache.Store(orig, m)
	return m
}

func makeDKey(parts ...string) string { return strings.Join(parts, dkeySep) }

func formatIdx6(i int) string {
	if i >= 0 && i < 1000000 {
		var b [6]byte
		b[5] = byte('0' + i%10)
		i /= 10
		b[4] = byte('0' + i%10)
		i /= 10
		b[3] = byte('0' + i%10)
		i /= 10
		b[2] = byte('0' + i%10)
		i /= 10
		b[1] = byte('0' + i%10)
		i /= 10
		b[0] = byte('0' + i%10)
		return string(b[:])
	}
	return fmt.Sprintf("%0*d", idxWidth, i)
}

// parseDKey 把 dkey 拆成 parent 与其余段。无分隔符时 segs 为 nil，代表整值行。
func parseDKey(dk string) (parent string, segs []string) {
	i := strings.Index(dk, dkeySep)
	if i < 0 {
		return dk, nil
	}
	return dk[:i], strings.Split(dk[i+len(dkeySep):], dkeySep)
}

// encodeValString 编码单行 kv_docs 的 JSON 字符串。
// 默认保持两空格缩进（json.MarshalIndent 逐字节等价），启用 compact 时输出紧凑 JSON。
func encodeValString(v any, compact bool) (string, error) {
	switch x := v.(type) {
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case int:
		return strconv.Itoa(x), nil
	case bool:
		if x {
			return "true", nil
		}
		return "false", nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if compact || len(raw) <= 2 || (raw[0] != '{' && raw[0] != '[') {
		return string(raw), nil
	}
	buf := indentBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	if err := json.Indent(buf, raw, "", "  "); err != nil {
		if buf.Cap() <= 64*1024 {
			indentBufPool.Put(buf)
		}
		return "", err
	}
	out := buf.String()
	if buf.Cap() <= 64*1024 {
		indentBufPool.Put(buf)
	}
	return out, nil
}

func elemKeyFieldIndices(t reflect.Type) [][]int {
	if cached, ok := elemKeyFieldCache.Load(t); ok {
		return cached.([][]int)
	}
	var indices [][]int
	for _, name := range []string{"ID", "GUID", "SquadID"} {
		if f, ok := t.FieldByName(name); ok && isIntKind(f.Type.Kind()) {
			indices = append(indices, f.Index)
		}
	}
	elemKeyFieldCache.Store(t, indices)
	return indices
}

// elemKeyOf 取列表元素的可读键：优先整型 ID，其次 GUID/SquadID，都为 0 或不存在
// （例如 Formation 只有 SquadID、元素为 nil）时退回列表序号。序号段已保证
// 唯一与顺序，这里只影响 dkey 的可读性。
func elemKeyOf(elem reflect.Value, idx int) string {
	v := elem
	for v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return strconv.Itoa(idx)
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.Struct {
		for _, fieldIdx := range elemKeyFieldIndices(v.Type()) {
			if n := v.FieldByIndex(fieldIdx).Int(); n != 0 {
				return strconv.FormatInt(n, 10)
			}
		}
	}
	return strconv.Itoa(idx)
}

func isIntKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return true
	}
	return false
}

func keyString(k reflect.Value) string {
	if isIntKind(k.Kind()) {
		return strconv.FormatInt(k.Int(), 10)
	}
	if k.Kind() == reflect.String {
		return k.String()
	}
	return fmt.Sprint(k.Interface())
}

// sortedReflectKeys 让写库顺序稳定（数字键按数值、其余按字面），便于比对两次
// Save 的字节差异。
func sortedReflectKeys(keys []reflect.Value) []reflect.Value {
	out := append([]reflect.Value(nil), keys...)
	if len(out) <= 1 {
		return out
	}
	if isIntKind(out[0].Kind()) {
		sort.Slice(out, func(i, j int) bool {
			return out[i].Int() < out[j].Int()
		})
		return out
	}
	if out[0].Kind() == reflect.String {
		sort.Slice(out, func(i, j int) bool {
			return out[i].String() < out[j].String()
		})
		return out
	}
	sort.Slice(out, func(i, j int) bool {
		if isIntKind(out[i].Kind()) && isIntKind(out[j].Kind()) {
			return out[i].Int() < out[j].Int()
		}
		return keyString(out[i]) < keyString(out[j])
	})
	return out
}

func sortedStringKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedInt32Keys[V any](m map[int32]V) []int32 {
	keys := make([]int32, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

func int32OrIdxKey(id int32, idx int) string {
	if id != 0 {
		return strconv.FormatInt(int64(id), 10)
	}
	return strconv.Itoa(idx)
}

// splitValue 把 parent 对应的一个值拆成若干 (dkey, val) 交给 emit 落库。
// 空容器不拆：必须留下 <parent> 一行 "[]"/"{}"，否则读回来是 nil 而不是空容器。
func splitValue(parent string, v any, emit func(dkey string, val any) error) error {
	// 高频具体类型快路径：消除 reflect.Value / MapKeys / MapIndex 反射分配，
	// 产出与下方通用反射路径 100% 逐字节等价的 dkey 与顺序。
	switch x := v.(type) {
	case []*model.PlayerEquip:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for i, el := range x {
			ek := strconv.Itoa(i)
			if el != nil {
				ek = int32OrIdxKey(el.ID, i)
			}
			if err := emit(parent+dkeySep+formatIdx6(i)+dkeySep+ek, el); err != nil {
				return err
			}
		}
		return nil
	case []*model.ArmorGirl:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for i, el := range x {
			ek := strconv.Itoa(i)
			if el != nil {
				ek = int32OrIdxKey(el.GUID, i)
			}
			if err := emit(parent+dkeySep+formatIdx6(i)+dkeySep+ek, el); err != nil {
				return err
			}
		}
		return nil
	case []*model.SupportGirl:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for i, el := range x {
			ek := strconv.Itoa(i)
			if el != nil {
				ek = int32OrIdxKey(el.ID, i)
			}
			if err := emit(parent+dkeySep+formatIdx6(i)+dkeySep+ek, el); err != nil {
				return err
			}
		}
		return nil
	case []*model.Formation:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for i, el := range x {
			ek := strconv.Itoa(i)
			if el != nil {
				ek = int32OrIdxKey(el.SquadID, i)
			}
			if err := emit(parent+dkeySep+formatIdx6(i)+dkeySep+ek, el); err != nil {
				return err
			}
		}
		return nil
	case []*model.DIYGroup:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for i, el := range x {
			ek := strconv.Itoa(i)
			if el != nil {
				ek = int32OrIdxKey(el.ID, i)
			}
			if err := emit(parent+dkeySep+formatIdx6(i)+dkeySep+ek, el); err != nil {
				return err
			}
		}
		return nil
	case []*model.PlayerMail:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for i, el := range x {
			ek := strconv.Itoa(i)
			if el != nil {
				ek = int32OrIdxKey(el.ID, i)
			}
			if err := emit(parent+dkeySep+formatIdx6(i)+dkeySep+ek, el); err != nil {
				return err
			}
		}
		return nil
	case map[int32]*model.PlayerItem:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			if err := emit(parent+dkeySep+strconv.FormatInt(int64(k), 10), x[k]); err != nil {
				return err
			}
		}
		return nil
	case map[int32]*model.PlayerTaskProgress:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			if err := emit(parent+dkeySep+strconv.FormatInt(int64(k), 10), x[k]); err != nil {
				return err
			}
		}
		return nil
	case map[int32]*model.PlayerHandbookGroup:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			if err := emit(parent+dkeySep+strconv.FormatInt(int64(k), 10), x[k]); err != nil {
				return err
			}
		}
		return nil
	case map[int32]int32:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			if err := emit(parent+dkeySep+strconv.FormatInt(int64(k), 10), x[k]); err != nil {
				return err
			}
		}
		return nil
	case map[string]int32:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedStringKeys(x) {
			if err := emit(parent+dkeySep+k, x[k]); err != nil {
				return err
			}
		}
		return nil
	case map[int32]bool:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			if err := emit(parent+dkeySep+strconv.FormatInt(int64(k), 10), x[k]); err != nil {
				return err
			}
		}
		return nil
	case map[int32]int64:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			if err := emit(parent+dkeySep+strconv.FormatInt(int64(k), 10), x[k]); err != nil {
				return err
			}
		}
		return nil
	case map[int32]map[int32]int32:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			child := strconv.FormatInt(int64(k), 10)
			inner := x[k]
			if len(inner) == 0 {
				if err := emit(parent+dkeySep+child, inner); err != nil {
					return err
				}
				continue
			}
			prefix := parent + dkeySep + child + dkeySep
			for _, ik := range sortedInt32Keys(inner) {
				if err := emit(prefix+strconv.FormatInt(int64(ik), 10), inner[ik]); err != nil {
					return err
				}
			}
		}
		return nil
	case map[int32]map[int32]string:
		if len(x) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedInt32Keys(x) {
			child := strconv.FormatInt(int64(k), 10)
			inner := x[k]
			if len(inner) == 0 {
				if err := emit(parent+dkeySep+child, inner); err != nil {
					return err
				}
				continue
			}
			prefix := parent + dkeySep + child + dkeySep
			for _, ik := range sortedInt32Keys(inner) {
				if err := emit(prefix+strconv.FormatInt(int64(ik), 10), inner[ik]); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return splitValueReflect(parent, v, emit)
}

func splitValueReflect(parent string, v any, emit func(dkey string, val any) error) error {
	rv := reflect.ValueOf(v)
	switch splitModeOf(v) {
	case modeList:
		for rv.Kind() == reflect.Ptr {
			rv = rv.Elem()
		}
		if rv.Len() == 0 {
			return emit(parent, v)
		}
		for i := 0; i < rv.Len(); i++ {
			dkey := parent + dkeySep + formatIdx6(i) + dkeySep + elemKeyOf(rv.Index(i), i)
			if err := emit(dkey, rv.Index(i).Interface()); err != nil {
				return err
			}
		}
		return nil
	case modeMap:
		keys := rv.MapKeys()
		if len(keys) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedReflectKeys(keys) {
			if err := emit(parent+dkeySep+keyString(k), rv.MapIndex(k).Interface()); err != nil {
				return err
			}
		}
		return nil
	case modeMapMap:
		keys := rv.MapKeys()
		if len(keys) == 0 {
			return emit(parent, v)
		}
		for _, k := range sortedReflectKeys(keys) {
			child := keyString(k)
			inner := rv.MapIndex(k)
			if inner.Len() == 0 {
				// nil 或空内层 map 保持原值（null / {}），不展开成叶子行。
				if err := emit(parent+dkeySep+child, inner.Interface()); err != nil {
					return err
				}
				continue
			}
			prefix := parent + dkeySep + child + dkeySep
			for _, ik := range sortedReflectKeys(inner.MapKeys()) {
				if err := emit(prefix+keyString(ik), inner.MapIndex(ik).Interface()); err != nil {
					return err
				}
			}
		}
		return nil
	default:
		return emit(parent, v)
	}
}

// joinAcc 把同一 parent 的多行重新拼回一份 JSON。
type joinAcc struct {
	mode       splitMode
	whole      []byte                       // 整值行：<parent>
	list       map[int]string               // 列表元素：序号 -> JSON
	obj        map[string]string            // 一层 map：child -> JSON
	childWhole map[string]string            // 两层 map 里保持整块值的 child（null / {}）
	obj2       map[string]map[string]string // 两层 map：child -> grandchild -> JSON
}

func newJoinAcc(mode splitMode) *joinAcc { return &joinAcc{mode: mode} }

func (a *joinAcc) add(segs []string, raw string) error {
	if len(segs) == 0 {
		a.whole = []byte(raw)
		return nil
	}
	switch a.mode {
	case modeList:
		if len(segs) != 2 {
			return fmt.Errorf("列表行需要 2 段 dkey，得到 %d 段", len(segs))
		}
		idx, err := strconv.Atoi(segs[0])
		if err != nil {
			return fmt.Errorf("列表序号 %q: %w", segs[0], err)
		}
		if a.list == nil {
			a.list = map[int]string{}
		}
		a.list[idx] = raw
	case modeMap:
		if len(segs) != 1 {
			return fmt.Errorf("map 行需要 1 段 dkey，得到 %d 段", len(segs))
		}
		if a.obj == nil {
			a.obj = map[string]string{}
		}
		a.obj[segs[0]] = raw
	case modeMapMap:
		switch len(segs) {
		case 1:
			if a.childWhole == nil {
				a.childWhole = map[string]string{}
			}
			a.childWhole[segs[0]] = raw
		case 2:
			if a.obj2 == nil {
				a.obj2 = map[string]map[string]string{}
			}
			if a.obj2[segs[0]] == nil {
				a.obj2[segs[0]] = map[string]string{}
			}
			a.obj2[segs[0]][segs[1]] = raw
		default:
			return fmt.Errorf("两层 map 行需要 1~2 段 dkey，得到 %d 段", len(segs))
		}
	default:
		return fmt.Errorf("标量域出现分段 dkey %q", makeDKey(segs...))
	}
	return nil
}

// build 把累加到的行拼成一份完整 JSON。行值都是本包自己写出的合法 JSON 片段，
// 因此直接拼装后整体交给 json.Unmarshal 校验。
func (a *joinAcc) build() ([]byte, error) {
	if a.whole != nil {
		return a.whole, nil
	}
	switch a.mode {
	case modeList:
		if len(a.list) == 0 {
			return nil, fmt.Errorf("空列表累加器")
		}
		idxs := make([]int, 0, len(a.list))
		for idx := range a.list {
			idxs = append(idxs, idx)
		}
		sort.Ints(idxs)
		elems := make([]json.RawMessage, 0, len(idxs))
		for _, idx := range idxs {
			elems = append(elems, json.RawMessage(a.list[idx]))
		}
		return json.Marshal(elems)
	case modeMap:
		if len(a.obj) == 0 {
			return nil, fmt.Errorf("空 map 累加器")
		}
		obj := make(map[string]json.RawMessage, len(a.obj))
		for k, raw := range a.obj {
			obj[k] = json.RawMessage(raw)
		}
		return json.Marshal(obj)
	case modeMapMap:
		if len(a.childWhole) == 0 && len(a.obj2) == 0 {
			return nil, fmt.Errorf("空两层 map 累加器")
		}
		obj := make(map[string]json.RawMessage, len(a.childWhole)+len(a.obj2))
		for child, raw := range a.childWhole {
			obj[child] = json.RawMessage(raw)
		}
		for child, inner := range a.obj2 {
			leaves := make(map[string]json.RawMessage, len(inner))
			for k, raw := range inner {
				leaves[k] = json.RawMessage(raw)
			}
			enc, err := json.Marshal(leaves)
			if err != nil {
				return nil, err
			}
			obj[child] = enc
		}
		return json.Marshal(obj)
	default:
		return nil, fmt.Errorf("标量域缺少整值行")
	}
}

// decodeDomainStr 从已按域分桶的 kv_docs 行切片归并还原出 parent -> V。
// 标量域的 dkey 就是 parent（可能含 '/'，例如账号 ID 或中文角色名），因此不做分段。
func decodeDomainStr[V any](domain string, rows []rawKVRow) (map[string]V, error) {
	if len(rows) == 0 {
		return map[string]V{}, nil
	}
	var zero V
	mode := splitModeOf(zero)
	accs := make(map[string]*joinAcc)
	for _, r := range rows {
		parent, segs := parseDKey(r.dkey)
		if mode == modeScalar {
			parent, segs = r.dkey, nil
		}
		acc := accs[parent]
		if acc == nil {
			acc = newJoinAcc(mode)
			accs[parent] = acc
		}
		if err := acc.add(segs, r.val); err != nil {
			return nil, fmt.Errorf("domain %s dkey %s: %w", domain, r.dkey, err)
		}
	}
	out := make(map[string]V, len(accs))
	for parent, acc := range accs {
		raw, err := acc.build()
		if err != nil {
			return nil, fmt.Errorf("domain %s parent %s: %w", domain, parent, err)
		}
		var v V
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, fmt.Errorf("domain %s parent %s: %w", domain, parent, err)
		}
		out[parent] = v
	}
	return out, nil
}

// decodeDomainInt 是 decodeDomainStr 的 int32 键版本：dkey 首段为十进制 uid。
func decodeDomainInt[V any](domain string, rows []rawKVRow) (map[int32]V, error) {
	if len(rows) == 0 {
		return map[int32]V{}, nil
	}
	str, err := decodeDomainStr[V](domain, rows)
	if err != nil {
		return nil, err
	}
	out := make(map[int32]V, len(str))
	for ks, v := range str {
		n, err := strconv.ParseInt(ks, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("domain %s key %s: %w", domain, ks, err)
		}
		out[int32(n)] = v
	}
	return out, nil
}
