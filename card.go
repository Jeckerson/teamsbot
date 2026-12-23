package teamsbot

import "maps"

// FullWidth returns a copy of an Adaptive Card that spans the whole chat pane.
// Without it Teams draws a card in a narrow column on desktop and web. On a
// phone every card is full width.
//
// The card you pass in is not changed, and other keys of its msteams object,
// such as the entities a mention needs, are kept.
func FullWidth(card map[string]any) map[string]any {
	wide := maps.Clone(card)
	if wide == nil {
		wide = map[string]any{}
	}
	msteams, _ := card["msteams"].(map[string]any)
	msteams = maps.Clone(msteams)
	if msteams == nil {
		msteams = map[string]any{}
	}
	msteams["width"] = "Full"
	wide["msteams"] = msteams
	return wide
}
