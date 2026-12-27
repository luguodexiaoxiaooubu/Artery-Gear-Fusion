package storage

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	fakeUIDOffset  int64 = 534268140
	fakeUIDModulus int64 = 1000000000
)

var fakeUIDDigitShifts = [9]int64{0, 1, 2, 3, 1, 2, 3, 2, 3}

// EncodeFakeUID mirrors the original client Utility.GetFakeUID(trueID)
// (work/device_lua_all/Utility.lua:3853-3897), mapping a real internal UID to its
// legacy 9-digit zero-padded display string. Kept for backward-compatible lookup
// of pre-hotfix clients and remembered legacy UIDs.
func EncodeFakeUID(trueID int32) string {
	if trueID <= 0 {
		return ""
	}
	input := int64(trueID)
	temp0 := (fakeUIDOffset + input) % fakeUIDModulus
	charA := input % 10
	t := temp0
	var result int64
	var pow int64 = 1
	for i := 0; i < 9; i++ {
		a := t % 10
		d := (a + fakeUIDDigitShifts[i]*charA) % 10
		result += d * pow
		t /= 10
		pow *= 10
	}
	return fmt.Sprintf("%09d", result)
}

// DecodeFakeUID inverts EncodeFakeUID (matching Utility.GetTrueUID).
// Accepts a 9-digit numeric string (or an 8-digit string if a leading zero was dropped).
func DecodeFakeUID(raw string) (int32, bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 9 && len(s) != 8 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	if len(s) == 8 {
		s = "0" + s
	}
	val, err := strconv.ParseInt(s, 10, 64)
	if err != nil || val < 0 || val >= fakeUIDModulus {
		return 0, false
	}
	charB := val % 10
	t := val
	var temp2 int64
	var pow int64 = 1
	for i := 0; i < 9; i++ {
		a := t % 10
		r := (a - fakeUIDDigitShifts[i]*charB) % 10
		if r < 0 {
			r += 10
		}
		temp2 += r * pow
		t /= 10
		pow *= 10
	}
	res := temp2 - fakeUIDOffset
	if res < 0 {
		res += fakeUIDModulus
	}
	if res <= 0 || res > int64(^uint32(0)>>1) {
		return 0, false
	}
	uid := int32(res)
	if EncodeFakeUID(uid) != s {
		return 0, false
	}
	return uid, true
}
