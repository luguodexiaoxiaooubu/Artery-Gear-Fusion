package config

// MainlineBranchRule describes the verified prerequisite set for one ordinary
// mainline branchType=1 combat node (SectionType=1, BranchType=1) from
// SectionData_Xls and ChapterData_Xls.
type MainlineBranchRule struct {
	ChapterID             int32
	SectionID             int32
	Prerequisites         []int32
	RenderedInChapterData bool
}

// mainlineBranchRules records every ordinary-mainline branchType=1 combat node
// verified against server SectionData_Xls and ChapterData_Xls.
//
// Notes on special config entries:
//   - Chapter 1 (16100121..16100123): 16100121.sectionRoad=[16900108] points to
//     a nonexistent section and none of 16100121..16100123 are listed in
//     ChapterData_Xls[30010001].sections, so the client cannot render them
//     without cdn/ modifications. They stay fail-closed (RenderedInChapterData=false).
//   - Chapter 5 plotlocks (16900452/16900481/16900483) have SectionType=2 and
//     are unlocked via ensureMainlinePlotLockUnlocked instead of this table.
//   - Chapter 6 (16100521): authoritative MapeventData_Xls exit 20050505 (6-5 =
//     16100505) unlocks 16100521 (SectionData.sectionRoad=[16100502] is stale).
//   - Chapter 9 (16100821): raw sectionRoad is [] in SectionData_Xls while
//     MapeventData_Xls exit 20080305 (9-3 = 16100803) unlocks 16100821.
//   - Chapter 10 (16100921): authoritative MapeventData_Xls exit 20090305 (10-3 =
//     16100903) unlocks 16100921 (SectionData.sectionRoad=[16100902] is stale).
//   - Chapter 11 (16101111): authoritative MapeventData_Xls exit 20100128 (11-6 =
//     16101106) unlocks [16901007, 16101107, 16101111] simultaneously; 16101111
//     appears padlocked with plotlock=16901007 enforced by plotlock entry gate.
var mainlineBranchRules = [...]MainlineBranchRule{
	// Chapter 1 (unrendered in ChapterData_Xls[30010001].sections, fail-closed boundary)
	{ChapterID: 30010001, SectionID: 16100121, Prerequisites: []int32{16900108}, RenderedInChapterData: false},
	{ChapterID: 30010001, SectionID: 16100122, Prerequisites: []int32{16100121}, RenderedInChapterData: false},
	{ChapterID: 30010001, SectionID: 16100123, Prerequisites: []int32{16100122}, RenderedInChapterData: false},

	// Chapter 2
	{ChapterID: 30010002, SectionID: 16110221, Prerequisites: []int32{16110202}, RenderedInChapterData: true},
	{ChapterID: 30010002, SectionID: 16110222, Prerequisites: []int32{16110221}, RenderedInChapterData: true},
	{ChapterID: 30010002, SectionID: 16110223, Prerequisites: []int32{16110222}, RenderedInChapterData: true},

	// Chapter 3
	{ChapterID: 30010003, SectionID: 16100221, Prerequisites: []int32{16100204}, RenderedInChapterData: true},
	{ChapterID: 30010003, SectionID: 16100222, Prerequisites: []int32{16100221}, RenderedInChapterData: true},
	{ChapterID: 30010003, SectionID: 16100223, Prerequisites: []int32{16100222}, RenderedInChapterData: true},

	// Chapter 4
	{ChapterID: 30010004, SectionID: 16100321, Prerequisites: []int32{16100302}, RenderedInChapterData: true},
	{ChapterID: 30010004, SectionID: 16100322, Prerequisites: []int32{16100321}, RenderedInChapterData: true},
	{ChapterID: 30010004, SectionID: 16100323, Prerequisites: []int32{16100308}, RenderedInChapterData: true},
	{ChapterID: 30010004, SectionID: 16100324, Prerequisites: []int32{16100323}, RenderedInChapterData: true},

	// Chapter 5
	{ChapterID: 30010005, SectionID: 16100421, Prerequisites: []int32{16100402}, RenderedInChapterData: true},
	{ChapterID: 30010005, SectionID: 16100422, Prerequisites: []int32{16100421}, RenderedInChapterData: true},
	{ChapterID: 30010005, SectionID: 16100423, Prerequisites: []int32{16100409}, RenderedInChapterData: true},
	{ChapterID: 30010005, SectionID: 16100424, Prerequisites: []int32{16100423}, RenderedInChapterData: true},

	// Chapter 6 (MapeventData 6-5 -> 16100521)
	{ChapterID: 30010006, SectionID: 16100521, Prerequisites: []int32{16100505}, RenderedInChapterData: true},
	{ChapterID: 30010006, SectionID: 16100522, Prerequisites: []int32{16100521}, RenderedInChapterData: true},
	{ChapterID: 30010006, SectionID: 16100523, Prerequisites: []int32{16100522}, RenderedInChapterData: true},
	{ChapterID: 30010006, SectionID: 16100524, Prerequisites: []int32{16100507}, RenderedInChapterData: true},
	{ChapterID: 30010006, SectionID: 16100525, Prerequisites: []int32{16100524}, RenderedInChapterData: true},
	{ChapterID: 30010006, SectionID: 16100526, Prerequisites: []int32{16100525}, RenderedInChapterData: true},

	// Chapter 7
	{ChapterID: 30010007, SectionID: 16100621, Prerequisites: []int32{16100603}, RenderedInChapterData: true},
	{ChapterID: 30010007, SectionID: 16100622, Prerequisites: []int32{16100621}, RenderedInChapterData: true},
	{ChapterID: 30010007, SectionID: 16100623, Prerequisites: []int32{16100622}, RenderedInChapterData: true},
	{ChapterID: 30010007, SectionID: 16100624, Prerequisites: []int32{16100607}, RenderedInChapterData: true},
	{ChapterID: 30010007, SectionID: 16100625, Prerequisites: []int32{16100624}, RenderedInChapterData: true},
	{ChapterID: 30010007, SectionID: 16100626, Prerequisites: []int32{16100625}, RenderedInChapterData: true},

	// Chapter 8
	{ChapterID: 30010008, SectionID: 16100721, Prerequisites: []int32{16100703}, RenderedInChapterData: true},
	{ChapterID: 30010008, SectionID: 16100722, Prerequisites: []int32{16100721}, RenderedInChapterData: true},
	{ChapterID: 30010008, SectionID: 16100723, Prerequisites: []int32{16100722}, RenderedInChapterData: true},
	{ChapterID: 30010008, SectionID: 16100724, Prerequisites: []int32{16100707}, RenderedInChapterData: true},
	{ChapterID: 30010008, SectionID: 16100725, Prerequisites: []int32{16100724}, RenderedInChapterData: true},
	{ChapterID: 30010008, SectionID: 16100726, Prerequisites: []int32{16100725}, RenderedInChapterData: true},

	// Chapter 9
	{ChapterID: 30010009, SectionID: 16100821, Prerequisites: []int32{16100803}, RenderedInChapterData: true},
	{ChapterID: 30010009, SectionID: 16100822, Prerequisites: []int32{16100821}, RenderedInChapterData: true},
	{ChapterID: 30010009, SectionID: 16100823, Prerequisites: []int32{16100822}, RenderedInChapterData: true},
	{ChapterID: 30010009, SectionID: 16100824, Prerequisites: []int32{16100807}, RenderedInChapterData: true},
	{ChapterID: 30010009, SectionID: 16100825, Prerequisites: []int32{16100824}, RenderedInChapterData: true},
	{ChapterID: 30010009, SectionID: 16100826, Prerequisites: []int32{16100825}, RenderedInChapterData: true},

	// Chapter 10 (MapeventData 10-3 -> 16100921)
	{ChapterID: 30010010, SectionID: 16100921, Prerequisites: []int32{16100903}, RenderedInChapterData: true},
	{ChapterID: 30010010, SectionID: 16100922, Prerequisites: []int32{16100921}, RenderedInChapterData: true},
	{ChapterID: 30010010, SectionID: 16100923, Prerequisites: []int32{16100922}, RenderedInChapterData: true},
	{ChapterID: 30010010, SectionID: 16100924, Prerequisites: []int32{16100923}, RenderedInChapterData: true},
	{ChapterID: 30010010, SectionID: 16100925, Prerequisites: []int32{16100924}, RenderedInChapterData: true},
	{ChapterID: 30010010, SectionID: 16100926, Prerequisites: []int32{16100925}, RenderedInChapterData: true},

	// Chapter 11 (MapeventData 11-6 -> 16101111, plotlock=16901007 enforced at entry/settle)
	{ChapterID: 30010011, SectionID: 16101111, Prerequisites: []int32{16101106}, RenderedInChapterData: true},
}

func cloneMainlineBranchRule(rule MainlineBranchRule) MainlineBranchRule {
	rule.Prerequisites = append([]int32(nil), rule.Prerequisites...)
	return rule
}

// MainlineBranchUnlockRules returns a defensive copy of ordinary-mainline
// branchType=1 unlock rules for chapterID.
func MainlineBranchUnlockRules(chapterID int32) []MainlineBranchRule {
	out := make([]MainlineBranchRule, 0)
	for _, rule := range mainlineBranchRules {
		if rule.ChapterID == chapterID {
			out = append(out, cloneMainlineBranchRule(rule))
		}
	}
	return out
}

// MainlineBranchRuleBySection returns the verified ordinary-mainline branch
// unlock rule for sectionID, if present.
func MainlineBranchRuleBySection(sectionID int32) (MainlineBranchRule, bool) {
	for _, rule := range mainlineBranchRules {
		if rule.SectionID == sectionID {
			return cloneMainlineBranchRule(rule), true
		}
	}
	return MainlineBranchRule{}, false
}

// MainlineBranchUnlockChapterIDs returns the ordinary chapters with branch rules
// in ascending chapter ID order.
func MainlineBranchUnlockChapterIDs() []int32 {
	out := make([]int32, 0, 11)
	var last int32
	for _, rule := range mainlineBranchRules {
		if rule.ChapterID != last {
			out = append(out, rule.ChapterID)
			last = rule.ChapterID
		}
	}
	return out
}

// MainlineChapterHasRenderedSection reports whether sectionID is listed in the
// authoritative un-truncated ChapterDataTable[chapterID].Sections slice.
func MainlineChapterHasRenderedSection(chapterID, sectionID int32) bool {
	entry := ChapterDataTable[chapterID]
	if entry == nil {
		return false
	}
	for _, id := range entry.Sections {
		if id == sectionID {
			return true
		}
	}
	return false
}
