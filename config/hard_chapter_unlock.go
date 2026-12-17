package config

// HardModeFunctionOpenID and HardModeFunctionOpenSectionID are the verified
// FunctionopenData_Xls row that exposes the global hard-mode entry.
const (
	HardModeFunctionOpenID        int32 = 17
	HardModeFunctionOpenSectionID int32 = 16100202
)

// HardChapterUnlockRequirement describes the verified entry gates for one hard
// chapter. The global hard-mode gate above applies to every row in this table.
// AltNormalPrerequisiteID holds an optional alternate verified normal-chapter
// prerequisite (e.g. Hard Ch 9 accepts MapeventData ev 20081102 -> 16100811 as
// well as Normal 9-10 -> 16100810 for legacy/I18n compatibility).
type HardChapterUnlockRequirement struct {
	ChapterID                int32
	NormalChapterID          int32
	EntranceSectionID        int32
	NormalPrerequisiteID     int32
	AltNormalPrerequisiteID  int32
	PreviousHardChapterID    int32
	PreviousHardFinalSection int32
}

var hardChapterUnlockRequirements = [...]HardChapterUnlockRequirement{
	{
		ChapterID:            30020001,
		NormalChapterID:      30010001,
		EntranceSectionID:    16300101,
		NormalPrerequisiteID: 16100110,
	},
	{
		ChapterID:                30020002,
		NormalChapterID:          30010002,
		EntranceSectionID:        16310201,
		NormalPrerequisiteID:     16110210,
		PreviousHardChapterID:    30020001,
		PreviousHardFinalSection: 16300110,
	},
	{
		ChapterID:                30020003,
		NormalChapterID:          30010003,
		EntranceSectionID:        16300201,
		NormalPrerequisiteID:     16100210,
		PreviousHardChapterID:    30020002,
		PreviousHardFinalSection: 16310210,
	},
	{
		ChapterID:                30020004,
		NormalChapterID:          30010004,
		EntranceSectionID:        16300301,
		NormalPrerequisiteID:     16100310,
		PreviousHardChapterID:    30020003,
		PreviousHardFinalSection: 16300210,
	},
	{
		ChapterID:                30020005,
		NormalChapterID:          30010005,
		EntranceSectionID:        16300401,
		NormalPrerequisiteID:     16100410,
		PreviousHardChapterID:    30020004,
		PreviousHardFinalSection: 16300310,
	},
	{
		ChapterID:                30020006,
		NormalChapterID:          30010006,
		EntranceSectionID:        16300501,
		NormalPrerequisiteID:     16100510,
		PreviousHardChapterID:    30020005,
		PreviousHardFinalSection: 16300410,
	},
	{
		ChapterID:                30020007,
		NormalChapterID:          30010007,
		EntranceSectionID:        16300601,
		NormalPrerequisiteID:     16100610,
		PreviousHardChapterID:    30020006,
		PreviousHardFinalSection: 16300510,
	},
	{
		ChapterID:                30020008,
		NormalChapterID:          30010008,
		EntranceSectionID:        16300701,
		NormalPrerequisiteID:     16100710,
		PreviousHardChapterID:    30020007,
		PreviousHardFinalSection: 16300610,
	},
	{
		ChapterID:                30020009,
		NormalChapterID:          30010009,
		EntranceSectionID:        16300801,
		NormalPrerequisiteID:     16100811, // MapeventData_Xls ev 20081102 -> 16300801
		AltNormalPrerequisiteID:  16100810, // Normal 9-10 (I18n / legacy compatibility)
		PreviousHardChapterID:    30020008,
		PreviousHardFinalSection: 16300710,
	},
	{
		ChapterID:                30020010,
		NormalChapterID:          30010010,
		EntranceSectionID:        16300901,
		NormalPrerequisiteID:     16100915, // Normal 10-10 (MapeventData_Xls ev 20091504 -> 16300901; 16100910 is 10-7)
		PreviousHardChapterID:    30020009,
		PreviousHardFinalSection: 16300810,
	},
	{
		ChapterID:                30020011,
		NormalChapterID:          30010011,
		EntranceSectionID:        16301001,
		NormalPrerequisiteID:     16101110,
		PreviousHardChapterID:    30020010,
		PreviousHardFinalSection: 16300910,
	},
	{
		ChapterID:                30020012,
		NormalChapterID:          30010012,
		EntranceSectionID:        16301201,
		NormalPrerequisiteID:     16101210,
		PreviousHardChapterID:    30020011,
		PreviousHardFinalSection: 16301010,
	},
	{
		ChapterID:                30020013,
		NormalChapterID:          30010013,
		EntranceSectionID:        16301301,
		NormalPrerequisiteID:     16101310,
		PreviousHardChapterID:    30020012,
		PreviousHardFinalSection: 16301210,
	},
	{
		ChapterID:                30020014,
		NormalChapterID:          30010014,
		EntranceSectionID:        16301401,
		NormalPrerequisiteID:     16101414,
		PreviousHardChapterID:    30020013,
		PreviousHardFinalSection: 16301310,
	},
	{
		ChapterID:                30020015,
		NormalChapterID:          30010015,
		EntranceSectionID:        16301501,
		NormalPrerequisiteID:     16101514,
		PreviousHardChapterID:    30020014,
		PreviousHardFinalSection: 16301414,
	},
	{
		ChapterID:                30020016,
		NormalChapterID:          30010016,
		EntranceSectionID:        16301601,
		NormalPrerequisiteID:     16101614,
		PreviousHardChapterID:    30020015,
		PreviousHardFinalSection: 16301514,
	},
	{
		ChapterID:                30020017,
		NormalChapterID:          30010017,
		EntranceSectionID:        16301701,
		NormalPrerequisiteID:     16101710,
		PreviousHardChapterID:    30020016,
		PreviousHardFinalSection: 16301614,
	},
}

// HardChapterInterludeGate describes the four real chapter-1 hard interludes.
// SectionData_Xls uses sectionRoad={} for these type=5 nodes, but exposes the
// exact numeric predecessor in Chapterbreaklock/newsectioncheck.
type HardChapterInterludeGate struct {
	ChapterID             int32
	SectionID             int32
	PrerequisiteSectionID int32
}

var hardChapterInterludeRules = [...]HardChapterInterludeGate{
	{ChapterID: 30020001, SectionID: 17000101, PrerequisiteSectionID: 16300104},
	{ChapterID: 30020001, SectionID: 17000102, PrerequisiteSectionID: 16300106},
	{ChapterID: 30020001, SectionID: 17000103, PrerequisiteSectionID: 16300108},
	{ChapterID: 30020001, SectionID: 17000104, PrerequisiteSectionID: 16300110},
}

// HardChapterBranchGate captures verified sectionType=1 branch roots whose
// SectionData.sectionRoad is empty but sectionUnlock names a numeric hard node.
type HardChapterBranchGate struct {
	ChapterID             int32
	SectionID             int32
	PrerequisiteSectionID int32
}

var hardChapterBranchRules = [...]HardChapterBranchGate{
	{ChapterID: 30020009, SectionID: 16300821, PrerequisiteSectionID: 16300803},
}

// HardSectionRoad preserves the authoritative intra-chapter unlock edges for
// verified hard chapters 1-17 (aligned with MapeventData_Xls type=2 triggers,
// including branch roots 16300521 <- 16300504 and 16300921 <- 16300903).
// Empty-road roots and final cross-chapter fields are not inferred from ids;
// the few verified exceptions are named explicitly.
type HardSectionRoad struct {
	ChapterID int32
	SectionID int32
	Roads     []int32
}

var hardChapterSectionRoads = map[int32][]HardSectionRoad{
	30020001: {
		{ChapterID: 30020001, SectionID: 16300102, Roads: []int32{16300101}},
		{ChapterID: 30020001, SectionID: 16300103, Roads: []int32{16300102}},
		{ChapterID: 30020001, SectionID: 16300104, Roads: []int32{16300103}},
		{ChapterID: 30020001, SectionID: 16300105, Roads: []int32{16300104}},
		{ChapterID: 30020001, SectionID: 16300106, Roads: []int32{16300105}},
		{ChapterID: 30020001, SectionID: 16300107, Roads: []int32{16300106}},
		{ChapterID: 30020001, SectionID: 16300108, Roads: []int32{16300107}},
		{ChapterID: 30020001, SectionID: 16300109, Roads: []int32{16300108}},
		{ChapterID: 30020001, SectionID: 16300110, Roads: []int32{16300109}},
		{ChapterID: 30020001, SectionID: 16300121, Roads: []int32{16300107}},
		{ChapterID: 30020001, SectionID: 16300122, Roads: []int32{16300121}},
		{ChapterID: 30020001, SectionID: 16300123, Roads: []int32{16300122}},
	},
	30020002: {
		{ChapterID: 30020002, SectionID: 16310202, Roads: []int32{16310201}},
		{ChapterID: 30020002, SectionID: 16310203, Roads: []int32{16310202}},
		{ChapterID: 30020002, SectionID: 16310204, Roads: []int32{16310203}},
		{ChapterID: 30020002, SectionID: 16310205, Roads: []int32{16310204}},
		{ChapterID: 30020002, SectionID: 16310206, Roads: []int32{16310205}},
		{ChapterID: 30020002, SectionID: 16310207, Roads: []int32{16310206}},
		{ChapterID: 30020002, SectionID: 16310208, Roads: []int32{16310207}},
		{ChapterID: 30020002, SectionID: 16310209, Roads: []int32{16310208}},
		{ChapterID: 30020002, SectionID: 16310210, Roads: []int32{16310209}},
		{ChapterID: 30020002, SectionID: 16310221, Roads: []int32{16310202}},
		{ChapterID: 30020002, SectionID: 16310222, Roads: []int32{16310221}},
		{ChapterID: 30020002, SectionID: 16310223, Roads: []int32{16310222}},
	},
	30020003: {
		{ChapterID: 30020003, SectionID: 16300202, Roads: []int32{16300201}},
		{ChapterID: 30020003, SectionID: 16300203, Roads: []int32{16300202}},
		{ChapterID: 30020003, SectionID: 16300204, Roads: []int32{16300203}},
		{ChapterID: 30020003, SectionID: 16300205, Roads: []int32{16300204}},
		{ChapterID: 30020003, SectionID: 16300206, Roads: []int32{16300205}},
		{ChapterID: 30020003, SectionID: 16300207, Roads: []int32{16300206}},
		{ChapterID: 30020003, SectionID: 16300208, Roads: []int32{16300207}},
		{ChapterID: 30020003, SectionID: 16300209, Roads: []int32{16300208}},
		{ChapterID: 30020003, SectionID: 16300210, Roads: []int32{16300209}},
		{ChapterID: 30020003, SectionID: 16300221, Roads: []int32{16300204}},
		{ChapterID: 30020003, SectionID: 16300222, Roads: []int32{16300221}},
		{ChapterID: 30020003, SectionID: 16300223, Roads: []int32{16300222}},
	},
	30020004: {
		{ChapterID: 30020004, SectionID: 16300302, Roads: []int32{16300301}},
		{ChapterID: 30020004, SectionID: 16300303, Roads: []int32{16300302}},
		{ChapterID: 30020004, SectionID: 16300304, Roads: []int32{16300303}},
		{ChapterID: 30020004, SectionID: 16300305, Roads: []int32{16300304}},
		{ChapterID: 30020004, SectionID: 16300306, Roads: []int32{16300305}},
		{ChapterID: 30020004, SectionID: 16300307, Roads: []int32{16300306}},
		{ChapterID: 30020004, SectionID: 16300308, Roads: []int32{16300307}},
		{ChapterID: 30020004, SectionID: 16300309, Roads: []int32{16300308}},
		{ChapterID: 30020004, SectionID: 16300310, Roads: []int32{16300309}},
		{ChapterID: 30020004, SectionID: 16300321, Roads: []int32{16300302}},
		{ChapterID: 30020004, SectionID: 16300322, Roads: []int32{16300321}},
		{ChapterID: 30020004, SectionID: 16300323, Roads: []int32{16300308}},
		{ChapterID: 30020004, SectionID: 16300324, Roads: []int32{16300323}},
	},
	30020005: {
		{ChapterID: 30020005, SectionID: 16300402, Roads: []int32{16300401}},
		{ChapterID: 30020005, SectionID: 16300403, Roads: []int32{16300402}},
		{ChapterID: 30020005, SectionID: 16300404, Roads: []int32{16300403}},
		{ChapterID: 30020005, SectionID: 16300405, Roads: []int32{16300404}},
		{ChapterID: 30020005, SectionID: 16300406, Roads: []int32{16300405}},
		{ChapterID: 30020005, SectionID: 16300407, Roads: []int32{16300406}},
		{ChapterID: 30020005, SectionID: 16300408, Roads: []int32{16300407}},
		{ChapterID: 30020005, SectionID: 16300409, Roads: []int32{16300408}},
		{ChapterID: 30020005, SectionID: 16300410, Roads: []int32{16300409}},
		{ChapterID: 30020005, SectionID: 16300421, Roads: []int32{16300402}},
		{ChapterID: 30020005, SectionID: 16300422, Roads: []int32{16300421}},
		{ChapterID: 30020005, SectionID: 16300423, Roads: []int32{16300409}},
		{ChapterID: 30020005, SectionID: 16300424, Roads: []int32{16300423}},
	},
	30020006: {
		{ChapterID: 30020006, SectionID: 16300502, Roads: []int32{16300501}},
		{ChapterID: 30020006, SectionID: 16300503, Roads: []int32{16300502}},
		{ChapterID: 30020006, SectionID: 16300504, Roads: []int32{16300503}},
		{ChapterID: 30020006, SectionID: 16300505, Roads: []int32{16300504}},
		{ChapterID: 30020006, SectionID: 16300506, Roads: []int32{16300505}},
		{ChapterID: 30020006, SectionID: 16300507, Roads: []int32{16300506}},
		{ChapterID: 30020006, SectionID: 16300508, Roads: []int32{16300507}},
		{ChapterID: 30020006, SectionID: 16300509, Roads: []int32{16300508}},
		{ChapterID: 30020006, SectionID: 16300510, Roads: []int32{16300509}},
		{ChapterID: 30020006, SectionID: 16300521, Roads: []int32{16300504}}, // MapeventData_Xls ev 30050404 & I18n: Hard 6-4
		{ChapterID: 30020006, SectionID: 16300522, Roads: []int32{16300521}},
		{ChapterID: 30020006, SectionID: 16300523, Roads: []int32{16300522}},
		{ChapterID: 30020006, SectionID: 16300524, Roads: []int32{16300507}},
		{ChapterID: 30020006, SectionID: 16300525, Roads: []int32{16300524}},
		{ChapterID: 30020006, SectionID: 16300526, Roads: []int32{16300525}},
	},
	30020007: {
		{ChapterID: 30020007, SectionID: 16300602, Roads: []int32{16300601}},
		{ChapterID: 30020007, SectionID: 16300603, Roads: []int32{16300602}},
		{ChapterID: 30020007, SectionID: 16300604, Roads: []int32{16300603}},
		{ChapterID: 30020007, SectionID: 16300605, Roads: []int32{16300604}},
		{ChapterID: 30020007, SectionID: 16300606, Roads: []int32{16300605}},
		{ChapterID: 30020007, SectionID: 16300607, Roads: []int32{16300606}},
		{ChapterID: 30020007, SectionID: 16300608, Roads: []int32{16300607}},
		{ChapterID: 30020007, SectionID: 16300609, Roads: []int32{16300608}},
		{ChapterID: 30020007, SectionID: 16300610, Roads: []int32{16300609}},
		{ChapterID: 30020007, SectionID: 16300621, Roads: []int32{16300603}},
		{ChapterID: 30020007, SectionID: 16300622, Roads: []int32{16300621}},
		{ChapterID: 30020007, SectionID: 16300623, Roads: []int32{16300622}},
		{ChapterID: 30020007, SectionID: 16300624, Roads: []int32{16300607}},
		{ChapterID: 30020007, SectionID: 16300625, Roads: []int32{16300624}},
		{ChapterID: 30020007, SectionID: 16300626, Roads: []int32{16300625}},
	},
	30020008: {
		{ChapterID: 30020008, SectionID: 16300702, Roads: []int32{16300701}},
		{ChapterID: 30020008, SectionID: 16300703, Roads: []int32{16300702}},
		{ChapterID: 30020008, SectionID: 16300704, Roads: []int32{16300703}},
		{ChapterID: 30020008, SectionID: 16300705, Roads: []int32{16300704}},
		{ChapterID: 30020008, SectionID: 16300706, Roads: []int32{16300705}},
		{ChapterID: 30020008, SectionID: 16300707, Roads: []int32{16300706}},
		{ChapterID: 30020008, SectionID: 16300708, Roads: []int32{16300707}},
		{ChapterID: 30020008, SectionID: 16300709, Roads: []int32{16300708}},
		{ChapterID: 30020008, SectionID: 16300710, Roads: []int32{16300709}},
		{ChapterID: 30020008, SectionID: 16300721, Roads: []int32{16300703}},
		{ChapterID: 30020008, SectionID: 16300722, Roads: []int32{16300721}},
		{ChapterID: 30020008, SectionID: 16300723, Roads: []int32{16300722}},
		{ChapterID: 30020008, SectionID: 16300724, Roads: []int32{16300707}},
		{ChapterID: 30020008, SectionID: 16300725, Roads: []int32{16300724}},
		{ChapterID: 30020008, SectionID: 16300726, Roads: []int32{16300725}},
	},
	30020009: {
		{ChapterID: 30020009, SectionID: 16300802, Roads: []int32{16300801}},
		{ChapterID: 30020009, SectionID: 16300803, Roads: []int32{16300802}},
		{ChapterID: 30020009, SectionID: 16300804, Roads: []int32{16300803}},
		{ChapterID: 30020009, SectionID: 16300805, Roads: []int32{16300804}},
		{ChapterID: 30020009, SectionID: 16300806, Roads: []int32{16300805}},
		{ChapterID: 30020009, SectionID: 16300807, Roads: []int32{16300806}},
		{ChapterID: 30020009, SectionID: 16300808, Roads: []int32{16300807}},
		{ChapterID: 30020009, SectionID: 16300809, Roads: []int32{16300808}},
		{ChapterID: 30020009, SectionID: 16300810, Roads: []int32{16300809}},
		{ChapterID: 30020009, SectionID: 16300822, Roads: []int32{16300821}},
		{ChapterID: 30020009, SectionID: 16300823, Roads: []int32{16300822}},
		{ChapterID: 30020009, SectionID: 16300824, Roads: []int32{16300807}},
		{ChapterID: 30020009, SectionID: 16300825, Roads: []int32{16300824}},
		{ChapterID: 30020009, SectionID: 16300826, Roads: []int32{16300825}},
	},
	30020010: {
		{ChapterID: 30020010, SectionID: 16300902, Roads: []int32{16300901}},
		{ChapterID: 30020010, SectionID: 16300903, Roads: []int32{16300902}},
		{ChapterID: 30020010, SectionID: 16300904, Roads: []int32{16300903}},
		{ChapterID: 30020010, SectionID: 16300905, Roads: []int32{16300904}},
		{ChapterID: 30020010, SectionID: 16300906, Roads: []int32{16300905}},
		{ChapterID: 30020010, SectionID: 16300907, Roads: []int32{16300906}},
		{ChapterID: 30020010, SectionID: 16300908, Roads: []int32{16300907}},
		{ChapterID: 30020010, SectionID: 16300909, Roads: []int32{16300908}},
		{ChapterID: 30020010, SectionID: 16300910, Roads: []int32{16300909}},
		{ChapterID: 30020010, SectionID: 16300921, Roads: []int32{16300903}}, // MapeventData_Xls ev 30090304: Hard 10-3
		{ChapterID: 30020010, SectionID: 16300922, Roads: []int32{16300921}},
		{ChapterID: 30020010, SectionID: 16300923, Roads: []int32{16300922}},
		{ChapterID: 30020010, SectionID: 16300924, Roads: []int32{16300923}},
		{ChapterID: 30020010, SectionID: 16300925, Roads: []int32{16300924}},
		{ChapterID: 30020010, SectionID: 16300926, Roads: []int32{16300925}},
	},
	30020011: {
		{ChapterID: 30020011, SectionID: 16301002, Roads: []int32{16301001}},
		{ChapterID: 30020011, SectionID: 16301003, Roads: []int32{16301002}},
		{ChapterID: 30020011, SectionID: 16301004, Roads: []int32{16301003}},
		{ChapterID: 30020011, SectionID: 16301005, Roads: []int32{16301004}},
		{ChapterID: 30020011, SectionID: 16301006, Roads: []int32{16301005}},
		{ChapterID: 30020011, SectionID: 16301007, Roads: []int32{16301006}},
		{ChapterID: 30020011, SectionID: 16301008, Roads: []int32{16301007}},
		{ChapterID: 30020011, SectionID: 16301009, Roads: []int32{16301008}},
		{ChapterID: 30020011, SectionID: 16301010, Roads: []int32{16301009}},
	},
	30020012: {
		{ChapterID: 30020012, SectionID: 16301202, Roads: []int32{16301201}},
		{ChapterID: 30020012, SectionID: 16301203, Roads: []int32{16301202}},
		{ChapterID: 30020012, SectionID: 16301204, Roads: []int32{16301203}},
		{ChapterID: 30020012, SectionID: 16301205, Roads: []int32{16301204}},
		{ChapterID: 30020012, SectionID: 16301206, Roads: []int32{16301205}},
		{ChapterID: 30020012, SectionID: 16301207, Roads: []int32{16301206}},
		{ChapterID: 30020012, SectionID: 16301208, Roads: []int32{16301207}},
		{ChapterID: 30020012, SectionID: 16301209, Roads: []int32{16301208}},
		{ChapterID: 30020012, SectionID: 16301210, Roads: []int32{16301209}},
	},
	30020013: {
		{ChapterID: 30020013, SectionID: 16301302, Roads: []int32{16301301}},
		{ChapterID: 30020013, SectionID: 16301303, Roads: []int32{16301302}},
		{ChapterID: 30020013, SectionID: 16301304, Roads: []int32{16301303}},
		{ChapterID: 30020013, SectionID: 16301305, Roads: []int32{16301304}},
		{ChapterID: 30020013, SectionID: 16301306, Roads: []int32{16301305}},
		{ChapterID: 30020013, SectionID: 16301307, Roads: []int32{16301306}},
		{ChapterID: 30020013, SectionID: 16301308, Roads: []int32{16301307}},
		{ChapterID: 30020013, SectionID: 16301309, Roads: []int32{16301308}},
		{ChapterID: 30020013, SectionID: 16301310, Roads: []int32{16301309}},
	},
	30020014: {
		{ChapterID: 30020014, SectionID: 16301402, Roads: []int32{16301401}},
		{ChapterID: 30020014, SectionID: 16301403, Roads: []int32{16301402}},
		{ChapterID: 30020014, SectionID: 16301404, Roads: []int32{16301403}},
		{ChapterID: 30020014, SectionID: 16301405, Roads: []int32{16301404}},
		{ChapterID: 30020014, SectionID: 16301406, Roads: []int32{16301405}},
		{ChapterID: 30020014, SectionID: 16301407, Roads: []int32{16301406}},
		{ChapterID: 30020014, SectionID: 16301408, Roads: []int32{16301407}},
		{ChapterID: 30020014, SectionID: 16301409, Roads: []int32{16301408}},
		{ChapterID: 30020014, SectionID: 16301410, Roads: []int32{16301409}},
		{ChapterID: 30020014, SectionID: 16301411, Roads: []int32{16301410}},
		{ChapterID: 30020014, SectionID: 16301412, Roads: []int32{16301411}},
		{ChapterID: 30020014, SectionID: 16301413, Roads: []int32{16301412}},
		{ChapterID: 30020014, SectionID: 16301414, Roads: []int32{16301413}},
	},
	30020015: {
		{ChapterID: 30020015, SectionID: 16301502, Roads: []int32{16301501}},
		{ChapterID: 30020015, SectionID: 16301503, Roads: []int32{16301502}},
		{ChapterID: 30020015, SectionID: 16301504, Roads: []int32{16301503}},
		{ChapterID: 30020015, SectionID: 16301505, Roads: []int32{16301504}},
		{ChapterID: 30020015, SectionID: 16301506, Roads: []int32{16301505}},
		{ChapterID: 30020015, SectionID: 16301507, Roads: []int32{16301506}},
		{ChapterID: 30020015, SectionID: 16301508, Roads: []int32{16301507}},
		{ChapterID: 30020015, SectionID: 16301509, Roads: []int32{16301508}},
		{ChapterID: 30020015, SectionID: 16301510, Roads: []int32{16301509}},
		{ChapterID: 30020015, SectionID: 16301511, Roads: []int32{16301510}},
		{ChapterID: 30020015, SectionID: 16301512, Roads: []int32{16301511}},
		{ChapterID: 30020015, SectionID: 16301513, Roads: []int32{16301512}},
		{ChapterID: 30020015, SectionID: 16301514, Roads: []int32{16301513}},
	},
	30020016: {
		{ChapterID: 30020016, SectionID: 16301602, Roads: []int32{16301601}},
		{ChapterID: 30020016, SectionID: 16301603, Roads: []int32{16301602}},
		{ChapterID: 30020016, SectionID: 16301604, Roads: []int32{16301603}},
		{ChapterID: 30020016, SectionID: 16301605, Roads: []int32{16301604}},
		{ChapterID: 30020016, SectionID: 16301606, Roads: []int32{16301605}},
		{ChapterID: 30020016, SectionID: 16301607, Roads: []int32{16301606}},
		{ChapterID: 30020016, SectionID: 16301608, Roads: []int32{16301607}},
		{ChapterID: 30020016, SectionID: 16301609, Roads: []int32{16301608}},
		{ChapterID: 30020016, SectionID: 16301610, Roads: []int32{16301609}},
		{ChapterID: 30020016, SectionID: 16301611, Roads: []int32{16301610}},
		{ChapterID: 30020016, SectionID: 16301612, Roads: []int32{16301611}},
		{ChapterID: 30020016, SectionID: 16301613, Roads: []int32{16301612}},
		{ChapterID: 30020016, SectionID: 16301614, Roads: []int32{16301613}},
	},
	30020017: {
		{ChapterID: 30020017, SectionID: 16301702, Roads: []int32{16301701}},
		{ChapterID: 30020017, SectionID: 16301703, Roads: []int32{16301702}},
		{ChapterID: 30020017, SectionID: 16301704, Roads: []int32{16301703}},
		{ChapterID: 30020017, SectionID: 16301705, Roads: []int32{16301704}},
		{ChapterID: 30020017, SectionID: 16301706, Roads: []int32{16301705}},
		{ChapterID: 30020017, SectionID: 16301707, Roads: []int32{16301706}},
		{ChapterID: 30020017, SectionID: 16301708, Roads: []int32{16301707}},
		{ChapterID: 30020017, SectionID: 16301709, Roads: []int32{16301708}},
		{ChapterID: 30020017, SectionID: 16301710, Roads: []int32{16301709}},
	},
}

// HardChapterUnlockRule returns one verified hard-chapter entry rule.
func HardChapterUnlockRule(chapterID int32) (HardChapterUnlockRequirement, bool) {
	for _, rule := range hardChapterUnlockRequirements {
		if rule.ChapterID == chapterID {
			return rule, true
		}
	}
	return HardChapterUnlockRequirement{}, false
}

// HardChapterUnlockRuleIDs returns the verified hard chapters in game order.
func HardChapterUnlockRuleIDs() []int32 {
	out := make([]int32, 0, len(hardChapterUnlockRequirements))
	for _, rule := range hardChapterUnlockRequirements {
		out = append(out, rule.ChapterID)
	}
	return out
}

// HardChapterInterludeRule returns a verified hard type=5 interlude rule.
func HardChapterInterludeRule(sectionID int32) (HardChapterInterludeGate, bool) {
	for _, rule := range hardChapterInterludeRules {
		if rule.SectionID == sectionID {
			return rule, true
		}
	}
	return HardChapterInterludeGate{}, false
}

// HardChapterInterludeRulesForChapter returns a defensive copy of a chapter's
// verified interludes in ChapterData order.
func HardChapterInterludeRulesForChapter(chapterID int32) []HardChapterInterludeGate {
	out := make([]HardChapterInterludeGate, 0, len(hardChapterInterludeRules))
	for _, rule := range hardChapterInterludeRules {
		if rule.ChapterID == chapterID {
			out = append(out, rule)
		}
	}
	return out
}

// HardChapterBranchRule returns a verified hard branch root with a numeric
// predecessor supplied by the original SectionData row.
func HardChapterBranchRule(sectionID int32) (HardChapterBranchGate, bool) {
	for _, rule := range hardChapterBranchRules {
		if rule.SectionID == sectionID {
			return rule, true
		}
	}
	return HardChapterBranchGate{}, false
}

// HardChapterBranchRulesForChapter returns verified hard branch roots whose
// sectionRoad is empty but whose original row carries a numeric predecessor.
func HardChapterBranchRulesForChapter(chapterID int32) []HardChapterBranchGate {
	out := make([]HardChapterBranchGate, 0, len(hardChapterBranchRules))
	for _, rule := range hardChapterBranchRules {
		if rule.ChapterID == chapterID {
			out = append(out, rule)
		}
	}
	return out
}

// HardChapterSectionOrder returns the ChapterData_Xls.sections order for a
// verified hard chapter. Progression is driven separately by sectionRoad.
func HardChapterSectionOrder(chapterID int32) ([]int32, bool) {
	if _, ok := HardChapterUnlockRule(chapterID); !ok {
		return nil, false
	}
	entry := ChapterDataTable[chapterID]
	if entry == nil || len(entry.Sections) == 0 {
		return nil, false
	}
	out := make([]int32, len(entry.Sections))
	copy(out, entry.Sections)
	return out, true
}

// HardChapterSectionRoads returns a defensive copy of all exact sectionRoad
// relations for a verified hard chapter.
func HardChapterSectionRoads(chapterID int32) []HardSectionRoad {
	rules := hardChapterSectionRoads[chapterID]
	if len(rules) == 0 {
		return nil
	}
	out := make([]HardSectionRoad, len(rules))
	for i, rule := range rules {
		out[i] = rule
		out[i].Roads = append([]int32(nil), rule.Roads...)
	}
	return out
}
