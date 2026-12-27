package steps

import (
	"slices"
	"strings"
	"testing"
)

// Every advice must name a key that is allowed at its place, or explain what does
// not exist.
func TestWordsGiveUsefulAdvice(t *testing.T) {
	for place, tt := range map[string]struct {
		words map[string]string
		known []string
	}{
		"verb":    {verbWords, verbNames()},
		"option":  {optionWords, names(stepFields)},
		"target":  {targetWords, names(targetFields)},
		"overlay": {overlayWords, names(overlayFields)},
		"top":     {scriptWords, append(names(scriptFields), "steps")},
		"role":    {roleWords, roles},
		"state":   {stateWords, states},
		"clock":   {clockWords, names(clockKeys)},
		"go":      {directionWords, []string{"back", "forward"}},
		"errors":  {pageErrorWords, names(pageErrorKeys)},
		"key":     {keyWords, namedKeys},

		"credential": {credentialWords, names(credentialKeys)},
	} {
		for word, advice := range tt.words {
			if bare(word) != word {
				t.Errorf("%s: %s is never found, write %s", place, word, bare(word))
			}
			if slices.Contains(tt.known, word) && place != "option" { // text is an option of some verbs only
				t.Errorf("%s: %s exists", place, word)
			}
			for part := range strings.SplitSeq(advice, "|") {
				if translate(word, tt.known, map[string]string{word: part}) == "" {
					t.Errorf("%s: the advice for %s is lost: %s", place, word, part)
				}
			}
		}
	}
}

// Words of Playwright, Cypress, Selenium and Testing Library, as a tester writes
// them in a file with snake case.
func TestWordsOfOtherToolsGetHelp(t *testing.T) {
	for place, words := range map[string]string{
		"verb": `dblclick tap type press_sequentially set_checked select_option set_input_files drag_to scroll_into_view_if_needed
			wait_for wait_for_selector wait_for_timeout wait_for_load_state wait_for_url reload go_back go_forward evaluate
			to_be_visible to_have_text to_contain_text to_have_value to_have_count to_have_url to_have_title inner_text
			text_content input_value get_attribute get_by_role get_by_text get_by_label get_by_placeholder get_by_test_id
			get_by_alt_text get_by_title frame_locator locator bring_to_front blur focus clear
			visit get rightclick should scroll_to scroll_into_view wait go_back intercept request log attach_file select_file
			send_keys double_click context_click move_to_element drag_and_drop find_element select_by_visible_text select_by_value
			select_by_index switch_to_frame switch_to_window switch_to_alert accept_alert execute_script implicitly_wait refresh
			back forward maximize_window close quit submit save_screenshot get_text is_displayed
			find_by_text query_by_role get_all_by_role find_by_label_text get_by_placeholder_text get_by_display_value keyboard
			triple_click tab select_options unhover paste to_be_in_the_document to_have_text_content wait_for_element_to_be_removed
			if loop repeat sleep pause scroll drop drag_by swipe`,
		"option": `timeout force has_text regex equals not visible iframe in inside file download popup alert as into if_exists times
			description with label wait`,
		"target": `id class_name xpath css_selector tag_name link_text aria_label data_testid data_cy test_id alt_text level index
			first last inner_text get_by_role get_by_text value timeout`,
	} {
		for word := range strings.FieldsSeq(words) {
			var source string
			switch place {
			case "verb":
				source = "  - " + word + ": a\n"
			case "option":
				source = "  - click: button\n    " + word + ": a\n  - expect: button\n    " + word + ": a\n  - fill: textbox\n    " + word +
					": a\n  - upload: button\n    " + word + ": a\n  - read: status\n    " + word + ": a\n  - select: listbox\n    " + word + ": a\n"
			case "target":
				source = "  - click: {" + word + ": a}\n"
			}
			_, err := Parse([]byte("steps:\n" + source))
			if err == nil || !strings.Contains(err.Error(), "did you mean") && !strings.Contains(err.Error(), "there is no") {
				t.Errorf("%s %s: %v", place, word, err)
			}
		}
	}
}

func TestEveryNameHasAnExample(t *testing.T) {
	for _, f := range stepFields {
		if f.ident != (f.example != "") {
			t.Errorf("%s has no example of a name", f.name)
		}
	}
}
