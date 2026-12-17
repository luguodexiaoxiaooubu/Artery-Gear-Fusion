package handler

import (
	"log"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// handbookUnlockGroupIDs 是客户端 UnlockData_Xls 中 contentType 含 AG
// 且 unlockContentType1 非空的全部行 id（195 个），即所有战姬的图鉴解锁组。
// 社区服务器开发期直接全解锁：新客户端 GetDataByType 为空时也是全解锁同一口径。
//
// t9：这 195 组是「AG 图鉴」基线，与图鉴事件组（contentType 含 11、id == 关卡
// sectionId）交集为空（work/_gen_handbook_unlock.py 已核对），所以二者可以安全
// 并存：基线恒发，事件组按通关进度门控（见 handbook.go handbookEventGroupsFor）。
var handbookUnlockGroupIDs = []int32{1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 12, 13, 14, 15, 16, 17, 19, 20, 21, 23, 24, 25, 26, 27, 28, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 41, 42, 43, 44, 46, 47, 48, 49, 50, 51, 52, 53, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66, 67, 68, 69, 70, 71, 73, 74, 75, 76, 77, 78, 79, 80, 81, 82, 83, 85, 86, 90, 93, 94, 95, 96, 97, 98, 99, 100, 101, 102, 104, 105, 106, 107, 108, 109, 110, 111, 112, 113, 114, 115, 119, 120, 124, 126, 127, 128, 129, 130, 138, 139, 140, 141, 143, 144, 146, 147, 155, 156, 157, 158, 160, 161, 162, 165, 166, 167, 168, 169, 170, 172, 174, 176, 178, 179, 183, 185, 190, 191, 192, 193, 197, 198, 201, 215, 216, 217, 218, 219, 220, 221, 222, 4001, 4002, 4003, 4011, 4012, 4013, 4014, 4015, 4016, 4021, 4022, 4023, 4024, 4025, 4026, 4027, 4031, 4041, 4051, 4052, 4053, 16015, 16016, 16017, 16047, 16048, 16049, 16050, 16051, 16052, 16053, 16054, 16055, 16056, 16057, 16058, 16065, 16066, 18010, 18011, 18012, 18029, 18030, 18031}

// buildPlayerFashions / buildPlayerFashionsWithOwned 下发已拥有战姬的默认皮肤与
// 玩家已持有皮肤（老客户端 CheckUnlock 靠它判断拥有），归属战姬表 id 统一通过
// config.ResolveFashionOwner(fid) 与内嵌表 config.FashionDataTable（shop_fashion_tables_gen.go）
// 解析 agBelonging，避免直接按实例 TableID 分桶：
// 剧情变体（如 10010001 序章妮欧、10010042 剧情洛贝莉亚）的 FashionID 指向正主
// 的 ShowAG，FashionData.agBelonging 是正主表 id。若按实例 TableID 下发，客户端
// AGFashionDataManager.UpdatePushData 在 AGFashionDataManager.lua:43 用
// m_AgSkinData[agBelonging]（正主桶）索引，而只建过变体桶，索引 nil 抛
// LuaException，穿过 SetPlayerInfo → OnPlayerInfoCallBack → cacheHandleMsg 不赋值
// → EventDispatcher 不派发 → UIMain 永不打开，卡在「点击任意处开始游戏」。
//
// 变体与正主共用同一归属桶（正主必在 agList 里），重复条目无害：客户端按
// m_AgSkinData[owner][fid] 幂等覆盖。老客户端 CheckUnlock(agBelonging, fid) 口径
// 也由此保住：皮肤永远记在 agBelonging 桶下。
func buildPlayerFashions(agList []*model.ArmorGirl, cfg *config.ConfigManager) []*pb.ArmorGirlFashion {
	return buildPlayerFashionsWithOwned(agList, nil, cfg)
}

func buildPlayerFashionsWithOwned(agList []*model.ArmorGirl, ownFashions []int32, cfg *config.ConfigManager) []*pb.ArmorGirlFashion {
	out := make([]*pb.ArmorGirlFashion, 0, len(agList)+len(ownFashions))
	seen := make(map[int32]bool, len(agList)+len(ownFashions))
	owners := make(map[int32]bool, len(agList))
	addFashion := func(fid int32) {
		if fid <= 0 || seen[fid] {
			return
		}
		owner, ok := config.ResolveFashionOwner(fid)
		if !ok || owner == 0 {
			log.Printf("[LOGIN] AgFashions fashion=%d 归属无法解析，跳过", fid)
			return
		}
		seen[fid] = true
		owners[owner] = true
		out = append(out, &pb.ArmorGirlFashion{
			ArmorGirlId: proto.Int32(owner),
			Fashions:    []*pb.Fashion{{Id: proto.Int32(fid)}},
		})
	}
	for _, ag := range agList {
		if ag == nil {
			continue
		}
		owners[ag.TableID] = true
		fid := ag.FashionID
		if fid == 0 && cfg != nil {
			if c, ok := cfg.GetArmorGirl(ag.TableID); ok && c != nil {
				fid = c.ShowAG
			}
		}
		addFashion(fid)
	}
	for _, fd := range config.FashionDataTable {
		if fd != nil && fd.DefaultMark == 1 && owners[fd.AgBelonging] {
			addFashion(fd.ID)
		}
	}
	for _, fid := range ownFashions {
		addFashion(fid)
	}
	return out
}
