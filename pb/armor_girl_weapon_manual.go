// Cmd 4043 ArmorGirlWeaponPush 包装，内部委托 ArmorGirlAndEquip.pb.go。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// ArmorGirlWeaponWire 是 ARMORGIRLWEAPON 的纯线格式载体。
type ArmorGirlWeaponWire struct {
	ID            int32
	WeaponID      int32
	LevelID       int32
	LevelUnlockID int32
}

func armorGirlWeaponToProto(w *ArmorGirlWeaponWire) *ArmorGirlWeapon {
	if w == nil {
		return nil
	}
	return &ArmorGirlWeapon{
		Id:            proto.Int32(w.ID),
		WeaponId:      proto.Int32(w.WeaponID),
		LevelId:       proto.Int32(w.LevelID),
		LevelUnlockId: proto.Int32(w.LevelUnlockID),
	}
}

// MarshalArmorGirlWeapon 编码单个专武拥有状态。
func MarshalArmorGirlWeapon(w *ArmorGirlWeaponWire) []byte {
	pw := armorGirlWeaponToProto(w)
	if pw == nil {
		return nil
	}
	return marshalProtoOrLog("MarshalArmorGirlWeapon", pw)
}

// UnmarshalArmorGirlWeapon 解码单个专武拥有状态。
func UnmarshalArmorGirlWeapon(data []byte) (*ArmorGirlWeaponWire, error) {
	var m ArmorGirlWeapon
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &ArmorGirlWeaponWire{
		ID:            m.GetId(),
		WeaponID:      m.GetWeaponId(),
		LevelID:       m.GetLevelId(),
		LevelUnlockID: m.GetLevelUnlockId(),
	}, nil
}

// MarshalArmorGirlWeaponPush 编码 4043 全量推送。
func MarshalArmorGirlWeaponPush(weapons []*ArmorGirlWeaponWire) ([]byte, error) {
	msg := &ArmorGirlWeaponPush{}
	for _, w := range weapons {
		if pw := armorGirlWeaponToProto(w); pw != nil {
			msg.ArmorGirlWeapon = append(msg.ArmorGirlWeapon, pw)
		}
	}
	return proto.Marshal(msg)
}
