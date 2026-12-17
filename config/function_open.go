package config

// ============================================================================
// FunctionopenData_Xls：功能开放条件表（CmdID 10023 FunctionPush 的数据源）
//
// 客户端 FunctionOpenData:GetIsOpen（Data/FunctionOpenData.lua:20~39）：
//   conditionType == 1 -> PlayerDataManager.GetPlayerLv() >= conditionParam
//   conditionType == 2 -> ChapterSectionDataManager.IsSectionCompleted(conditionParam)
// 其它类型客户端不会置为开启；本模块把 conditionType==0 视为无条件开启。
//
// 数据优先 server/data/config；该表历史上只存在于 client_dump/configs，
// 因此保留只读回退（不会写客户端文件）。
// ============================================================================

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// FunctionOpenConfig 对应 FunctionopenData_Xls 的一行。
type FunctionOpenConfig struct {
	ID             int32  `json:"id"`
	OpenTime       int64  `json:"openTime"`
	ConditionType  int32  `json:"conditionType"`
	ConditionParam int32  `json:"conditionParam"`
	Priority       int32  `json:"priority"`
	IsShow         int32  `json:"isShow"`
	Title          string `json:"title"`
}

var (
	functionOpenMu     sync.RWMutex
	functionOpenKey    string
	functionOpenEpoch  uint64
	functionOpenLoaded bool
	functionOpenRows   map[int32]*FunctionOpenConfig
)

func functionOpenCacheKey() string {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	return cwd + "\x00" + strings.Join(configDirCandidates(""), "\x00")
}

// GetFunctionOpenTable 返回 FunctionopenData_Xls（只读，按 id 索引）。
// 按当前目录候选键与全局重载代次缓存，当 AGF_CONFIG_DIR / 工作目录切换或热重载时自动刷新。
// 表缺失时回落内置 Lua 真源表并记录一次日志（不致命：override 仍可解锁指定功能）。
func GetFunctionOpenTable() map[int32]*FunctionOpenConfig {
	key := functionOpenCacheKey()
	epoch := currentGlobalConfigReloadEpoch()

	functionOpenMu.RLock()
	if functionOpenLoaded && functionOpenKey == key && functionOpenEpoch == epoch {
		rows := functionOpenRows
		functionOpenMu.RUnlock()
		return rows
	}
	functionOpenMu.RUnlock()

	functionOpenMu.Lock()
	defer functionOpenMu.Unlock()
	if functionOpenLoaded && functionOpenKey == key && functionOpenEpoch == epoch {
		return functionOpenRows
	}
	rows := loadFunctionOpenTable()
	functionOpenRows = rows
	functionOpenKey = key
	functionOpenEpoch = epoch
	functionOpenLoaded = true
	return rows
}

func loadFunctionOpenTable() map[int32]*FunctionOpenConfig {
	out := map[int32]*FunctionOpenConfig{}
	// 复用统一配表目录探测（支持 AGF_CONFIG_DIR / AGF_DATA_DIR / exeDir/data/config / CWD），不做 client_dump 运行时回退。
	for _, d := range configDirCandidates("") {
		p := filepath.Join(d, "FunctionopenData_Xls.json")
		rows := map[int32]*FunctionOpenConfig{}
		err := loadJSONMap(p, &rows)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			log.Printf("[CONFIG] FunctionopenData_Xls 解析失败: path=%s err=%v", p, err)
			return out
		}
		if len(rows) > 0 {
			log.Printf("[CONFIG] FunctionopenData loaded: %s rows=%d", p, len(rows))
			return rows
		}
	}
	for _, row := range SystemsFunctionOpenRows() {
		if row != nil && row.ID > 0 {
			out[row.ID] = row
		}
	}
	log.Printf("[CONFIG] FunctionopenData loaded from embedded Lua table: rows=%d", len(out))
	return out
}

// LoadFunctionOpenOverride 读取一个 override JSON（形如 [7]）。
// 文件不存在或格式非法返回 ok=false；空数组是合法值（显式禁用覆盖）。
func LoadFunctionOpenOverride(path string) ([]int32, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var ids []int32
	if err := json.Unmarshal(data, &ids); err != nil {
		return nil, false
	}
	seen := make(map[int32]bool, len(ids))
	out := make([]int32, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, true
}

var (
	fnOpenMu     sync.Mutex
	fnOpenIDs    []int32
	fnOpenLoaded bool
	fnOpenCwd    string
)

// FunctionOpenOverrideIDs 返回当前生效的覆盖集合。
//
// 依次查找 server/data/config、data、仓库根等位置的 function_open_override.json。
// 文件缺失、格式非法或为空数组一律视为空列表（不致命，也不提供任何代码默认值）；
// 7 等解锁 id 只能由该 JSON 文件显式提供。
func FunctionOpenOverrideIDs() []int32 {
	// 10002 每次登录都会调用本函数：历史实现每次都重新探测 5 个路径并读文件，
	// 且没有任何日志。现在改为【进程内只加载一次 + 一条启动日志】。
	//
	// 测试会用 t.Chdir 切到临时目录，因此工作目录变化时自动重建缓存
	// （内部失效，不提供任何导出的重置入口）。
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}

	// 只用一把锁：加载、判定、赋值全部在锁内，避免"锁内重置 Once、锁外 Do"的竞态。
	// cwd 变化（测试 t.Chdir）视为缓存失效，重新加载一次。
	fnOpenMu.Lock()
	if fnOpenLoaded && fnOpenCwd == cwd {
		ids := fnOpenIDs
		fnOpenMu.Unlock()
		return ids
	}
	ids, path := resolveFunctionOpenOverride()
	fnOpenIDs = ids
	fnOpenLoaded = true
	fnOpenCwd = cwd
	fnOpenMu.Unlock()

	// 日志放在锁外：只有真正加载的那一次会走到这里。
	if path != "" {
		log.Printf("[CONFIG] function_open_override applied: path=%s ids=%v", path, ids)
	} else {
		log.Printf("[CONFIG] function_open_override not found (probed 5 candidates); override disabled")
	}
	return ids
}

// resolveFunctionOpenOverride 探测候选路径，返回 (ids, 命中的路径)；未命中路径为空串。
func resolveFunctionOpenOverride() ([]int32, string) {
	for _, p := range []string{
		filepath.Join("data", "config", "function_open_override.json"),
		filepath.Join("server", "data", "config", "function_open_override.json"),
		filepath.Join("..", "data", "config", "function_open_override.json"),
		filepath.Join("..", "..", "data", "config", "function_open_override.json"),
		"function_open_override.json",
	} {
		if ids, ok := LoadFunctionOpenOverride(p); ok {
			return ids, p
		}
	}
	return nil, ""
}
