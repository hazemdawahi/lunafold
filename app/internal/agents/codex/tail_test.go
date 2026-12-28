package codex

import (
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What the events of the table below begin with.
const (
	testFilesUser    = `{"sessionUpdate":"user_message_chunk","content":`
	testFilesAgent   = `{"sessionUpdate":"agent_message_chunk","content":`
	testFilesThought = `{"sessionUpdate":"agent_thought_chunk","content":`
	testFilesCall    = `{"sessionUpdate":"tool_call","toolCallId":"c1",`
	testFilesDone    = `{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed"`
	testFilesFailed  = `{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"failed"`
	testFilesPixel   = "iVBORw0KGgo="
)

func testFilesText(s string) string { return `{"type":"text","text":` + testFilesJSON(s) + `}` }

// testFilesOut is a tool's result with texts.
func testFilesOut(texts ...string) string {
	var out []string
	for _, s := range texts {
		out = append(out, `{"type":"content","content":`+testFilesText(s)+`}`)
	}
	return `,"content":[` + strings.Join(out, ",") + `]}`
}

// TestTailTable is the table of agents.md §8.6: each kind of record, as a newer session holds it and as an older one does,
// and the events that both give.
func TestTailTable(t *testing.T) {
	call := func(kind, title, input, locations, content string) string {
		if input != "" {
			input = `"rawInput":` + input + `,`
		}
		return "tool:c1 " + testFilesCall + `"title":` + testFilesJSON(title) + `,"kind":"` + kind + `","status":"in_progress",` + input +
			`"locations":[` + locations + `],"content":[` + content + `]}`
	}
	const done, failed = "tool:c1:result " + testFilesDone, "tool:c1:result " + testFilesFailed
	command := func(script, cwd, parsed, rest string) string {
		return `{"type":"CommandExecution","id":"c1","process_id":"7","command":["/bin/zsh","-lc",` + testFilesJSON(script) + `],"cwd":"` + cwd + `","parsed_cmd":[` + parsed + `],"source":"agent",` + rest + `}`
	}
	exec := func(name, args, output string) []string {
		return []string{`model {"type":"function_call","id":"fc_1","name":"` + name + `","arguments":` + testFilesJSON(args) + `,"call_id":"c1"}`,
			`model {"type":"function_call_output","id":"fco_1","call_id":"c1","output":` + output + `}`}
	}
	const ran = `Chunk ID: 1a2b\nWall time: 0.0100 seconds\nProcess exited with code 0\nOriginal token count: 3\nOutput:\n`
	const cwd = "file:///Users/sam/dev/app/my%20f%C3%BCn"

	for _, c := range []struct {
		name  string
		item  string   // the payload's item, or a whole event
		older []string // "event ..." and "model ..." lines
		want  []string
		// wantOlder, when an older session says less.
		wantOlder []string
	}{
		{name: "a prompt with pictures",
			item: `{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"What is <b>this</b>?\nLook.","text_elements":[]},{"type":"image","image_url":"data:image/png;base64,` + testFilesPixel + `"},` +
				`{"type":"image","file_id":"file_1"},{"type":"local_image","path":"/tmp/a.png"},{"type":"skill","name":"lint","path":"/s/SKILL.md"},{"type":"text","text":""}]}`,
			older: []string{`model {"type":"message","id":"u1","role":"user","content":[{"type":"input_text","text":"What is"}]}`,
				`event {"type":"user_message","message":"What is <b>this</b>?\nLook.","images":["data:image/png;base64,` + testFilesPixel + `"],"file_ids":["file_1"],"local_images":["/tmp/a.png"]}`},
			want: []string{"msg:u1:0 " + testFilesUser + testFilesText("What is <b>this</b>?\nLook.") + `,"messageId":"u1"}`,
				"msg:u1:1 " + testFilesUser + `{"type":"image","data":"` + testFilesPixel + `","mimeType":"image/png"},"messageId":"u1"}`,
				"msg:u1:2 " + testFilesUser + testFilesText("[image]") + `,"messageId":"u1"}`,
				"msg:u1:3 " + testFilesUser + testFilesText("[image]") + `,"messageId":"u1"}`}},
		{name: "an answer in two parts",
			item: `{"type":"AgentMessage","id":"msg_1","content":[{"type":"Text","text":"One."},{"type":"Text","text":"Two."}],"phase":"commentary"}`,
			older: []string{`event {"type":"agent_message","message":"One."}`, `event {"type":"agent_message","message":"Two."}`,
				`model {"type":"message","id":"msg_1","role":"assistant","content":[]}`},
			want: []string{"msg:msg_1:0 " + testFilesAgent + testFilesText("One.") + `,"messageId":"msg_1"}`,
				"msg:msg_1:1 " + testFilesAgent + testFilesText("Two.") + `,"messageId":"msg_1"}`}},
		{name: "a prompt without an id", // in an older session the answer's id, in the line before it, is not the prompt's
			item: `{"type":"UserMessage","content":[{"type":"text","text":"Go on"}]}`,
			older: []string{`event {"type":"agent_message","message":"Hi."}`, `model {"type":"message","id":"msg_1","role":"assistant","content":[]}`,
				`event {"type":"user_message","message":"Go on"}`},
			want: []string{"msg:HASH:0 " + testFilesUser + testFilesText("Go on") + `,"messageId":"HASH"}`},
			wantOlder: []string{"msg:msg_1:0 " + testFilesAgent + testFilesText("Hi.") + `,"messageId":"msg_1"}`,
				"msg:HASH:0 " + testFilesUser + testFilesText("Go on") + `,"messageId":"HASH"}`}},
		{name: "a plan is a message",
			item:  `{"type":"Plan","id":"turn-1-plan","text":"1. Look\n2. Fix"}`,
			older: []string{`event {"type":"item_completed","item":{"type":"Plan","id":"turn-1-plan","text":"1. Look\n2. Fix"}}`},
			want:  []string{"msg:turn-1-plan:0 " + testFilesAgent + testFilesText("1. Look\n2. Fix") + `,"messageId":"turn-1-plan"}`}},
		{name: "a thought by its summary",
			item: `{"type":"Reasoning","id":"rs_1","summary_text":["**Look**","**Then fix**"],"raw_content":["hm"]}`,
			older: []string{`event {"type":"agent_reasoning","text":"**Look**"}`, `event {"type":"agent_reasoning","text":"**Then fix**"}`,
				`event {"type":"agent_reasoning_raw_content","text":"hm"}`, `model {"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"x"}`},
			want: []string{"msg:rs_1:0 " + testFilesThought + testFilesText("**Look**") + `,"messageId":"rs_1"}`,
				"msg:rs_1:1 " + testFilesThought + testFilesText("**Then fix**") + `,"messageId":"rs_1"}`}},
		{name: "a thought without a summary",
			item:  `{"type":"Reasoning","id":"rs_1","summary_text":[],"raw_content":["hm"]}`,
			older: []string{`event {"type":"agent_reasoning_raw_content","text":"hm"}`, `model {"type":"reasoning","id":"rs_1","summary":[]}`},
			want:  []string{"msg:rs_1:0 " + testFilesThought + testFilesText("hm") + `,"messageId":"rs_1"}`}},
		{name: "a hidden thought",
			item:  `{"type":"Reasoning","id":"rs_1","summary_text":[],"raw_content":[]}`,
			older: []string{`model {"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"x"}`}},

		{name: "a command",
			item:  command("make test && echo ok", cwd, `{"type":"unknown","cmd":"make test && echo ok"}`, `"status":"completed","aggregated_output":"ok\n","exit_code":0`),
			older: exec("exec_command", `{"cmd":"make test && echo ok","workdir":"/Users/sam/dev/app/my fün"}`, `"`+ran+`ok\n"`),
			want: []string{call("execute", "make test && echo ok", `{"command":"make test && echo ok","cwd":"/Users/sam/dev/app/my fün"}`, "", ""),
				done + testFilesOut("ok\n")}},
		{name: "a command that failed",
			item:  command("false", cwd, `{"type":"unknown","cmd":"false"}`, `"status":"failed","aggregated_output":"","exit_code":1`),
			older: exec("shell", `{"command":["bash","-lc","false"],"workdir":"/Users/sam/dev/app/my fün"}`, `"Exit code: 1\nWall time: 0 seconds\nOutput:\n"`),
			want:  []string{call("execute", "false", `{"command":"false","cwd":"/Users/sam/dev/app/my fün"}`, "", ""), failed + "}"}},
		{name: "a command that was refused",
			item:  command("touch x", cwd, `{"type":"unknown","cmd":"touch x"}`, `"status":"declined"`),
			older: exec("shell_command", `{"command":"touch x","workdir":"/Users/sam/dev/app/my fün"}`, `"aborted by user after 0.1s"`),
			want:  []string{call("execute", "touch x", `{"command":"touch x","cwd":"/Users/sam/dev/app/my fün"}`, "", ""), failed + "}"},
			wantOlder: []string{call("execute", "touch x", `{"command":"touch x","cwd":"/Users/sam/dev/app/my fün"}`, "", ""),
				failed + testFilesOut("aborted by user after 0.1s")}},
		{name: "a command in the first form of all",
			item: command("ls", "/Users/sam", ``, `"status":"failed","aggregated_output":"gone\n","exit_code":2`),
			older: []string{`model {"type":"local_shell_call","id":"ls_1","call_id":"c1","status":"completed","action":{"type":"exec","command":["bash","-lc","ls"],"working_directory":"/Users/sam"}}`,
				`model {"type":"function_call_output","call_id":"c1","output":"{\"output\":\"gone\\n\",\"metadata\":{\"exit_code\":2,\"duration_seconds\":0.1}}"}`},
			want: []string{call("execute", "ls", `{"command":"ls","cwd":"/Users/sam"}`, "", ""), failed + testFilesOut("gone\n")}},
		{name: "a file is read",
			item: command("cat ../notes.txt", cwd, `{"type":"read","cmd":"cat ../notes.txt","name":"notes.txt","path":"../notes.txt"}`, `"status":"completed","aggregated_output":"hi\n","exit_code":0`),
			want: []string{call("read", "Read file '/Users/sam/dev/app/notes.txt'", `{"command":"cat ../notes.txt","cwd":"/Users/sam/dev/app/my fün"}`, `{"path":"/Users/sam/dev/app/notes.txt"}`, ""),
				done + testFilesOut("hi\n")}},
		{name: "a folder is listed",
			item: command("ls src", cwd, `{"type":"list_files","cmd":"ls src","path":"src"}`, `"status":"completed","aggregated_output":"a\n","exit_code":0`),
			want: []string{call("read", "List files in 'src'", `{"command":"ls src","cwd":"/Users/sam/dev/app/my fün"}`, "", ""), done + testFilesOut("a\n")}},
		{name: "this folder is listed",
			item: command("ls", cwd, `{"type":"list_files","cmd":"ls","path":null}`, `"status":"completed","exit_code":0`),
			want: []string{call("read", "List files", `{"command":"ls","cwd":"/Users/sam/dev/app/my fün"}`, "", ""), done + "}"}},
		{name: "a search",
			item: command("rg cart src", cwd, `{"type":"search","cmd":"rg cart src","query":"cart","path":"src"}`, `"status":"completed","exit_code":0`),
			want: []string{call("search", "Search for 'cart' in src", `{"command":"rg cart src","cwd":"/Users/sam/dev/app/my fün"}`, "", ""), done + "}"}},
		{name: "two actions are one command",
			item: command("ls && cat a", cwd, `{"type":"list_files","cmd":"ls","path":null},{"type":"read","cmd":"cat a","name":"a","path":"a"}`, `"status":"completed","exit_code":0`),
			want: []string{call("execute", "ls && cat a", `{"command":"ls && cat a","cwd":"/Users/sam/dev/app/my fün"}`, "", ""), done + "}"}},

		{name: "files are changed",
			item: `{"type":"FileChange","id":"c1","changes":{"/w/new.txt":{"type":"add","content":"one\n"},"/w/gone.txt":{"type":"delete","content":"old\n"},` +
				`"/w/a.go":{"type":"update","unified_diff":"@@ -1,2 +1,2 @@\n package a\n-var x = 1\n+var x = 2\n@@ -9 +9,2 @@\n+// end\n }\n\\ No newline at end of file\n","move_path":"/w/b.go"}},"status":"completed","stdout":"Success.","stderr":""}`,
			older: []string{`model {"type":"custom_tool_call","id":"ct_1","call_id":"c1","name":"apply_patch","input":"*** Begin Patch"}`,
				`event {"type":"patch_apply_end","call_id":"c1","turn_id":"turn-1","stdout":"Success.","stderr":"","success":true,"changes":{"/w/new.txt":{"type":"add","content":"one\n"},"/w/gone.txt":{"type":"delete","content":"old\n"},` +
					`"/w/a.go":{"type":"update","unified_diff":"@@ -1,2 +1,2 @@\n package a\n-var x = 1\n+var x = 2\n@@ -9 +9,2 @@\n+// end\n }\n\\ No newline at end of file\n","move_path":"/w/b.go"}},"status":"completed"}`,
				`model {"type":"custom_tool_call_output","call_id":"c1","output":"Exit code: 0\nWall time: 0.1 seconds\nOutput:\nSuccess."}`},
			want: []string{call("edit", "Editing files", "", `{"path":"/w/a.go"},{"path":"/w/b.go"},{"path":"/w/gone.txt"},{"path":"/w/new.txt"}`,
				`{"type":"diff","path":"/w/b.go","oldText":"package a\nvar x = 1\n","newText":"package a\nvar x = 2\n"},`+
					`{"type":"diff","path":"/w/b.go","oldText":"}","newText":"// end\n}"},`+
					`{"type":"diff","path":"/w/gone.txt","oldText":"old\n","newText":""},`+
					`{"type":"diff","path":"/w/new.txt","oldText":null,"newText":"one\n"}`), done + "}"}},
		{name: "a change that failed",
			item: `{"type":"FileChange","id":"c1","changes":{"/w/a.txt":{"type":"add","content":"x"}},"status":"failed","stdout":"","stderr":"Permission denied"}`,
			older: []string{`event {"type":"patch_apply_end","call_id":"c1","stdout":"","stderr":"Permission denied","success":false,"changes":{"/w/a.txt":{"type":"add","content":"x"}},"status":"failed"}`,
				`model {"type":"custom_tool_call_output","call_id":"c1","output":"Exit code: 1\nWall time: 0 seconds\nOutput:\nPermission denied"}`},
			want: []string{call("edit", "Editing files", "", `{"path":"/w/a.txt"}`, `{"type":"diff","path":"/w/a.txt","oldText":null,"newText":"x"}`),
				failed + `,"content":[{"type":"diff","path":"/w/a.txt","oldText":null,"newText":"x"},{"type":"content","content":` + testFilesText("Permission denied") + `}]}`}},
		{name: "a file that only moves",
			item: `{"type":"FileChange","id":"c1","changes":{"/w/a.txt":{"type":"update","unified_diff":"","move_path":"/w/b.txt"}},"status":"completed"}`,
			want: []string{call("edit", "Editing files", "", `{"path":"/w/a.txt"},{"path":"/w/b.txt"}`, `{"type":"diff","path":"/w/b.txt","oldText":"","newText":""}`), done + "}"}},

		{name: "an MCP tool",
			item: `{"type":"McpToolCall","id":"c1","server":"shop","tool":"stock","arguments":{"n":1},"status":"completed","result":{"content":[{"type":"text","text":"3 left"},{"type":"image","data":"` + testFilesPixel + `","mimeType":"image/png"},{"type":"audio","data":"x","mimeType":"audio/wav"}],"isError":false}}`,
			older: []string{`model {"type":"function_call","name":"shop__stock","arguments":"{\"n\":1}","call_id":"c1"}`,
				`event {"type":"mcp_tool_call_end","call_id":"c1","invocation":{"server":"shop","tool":"stock","arguments":{"n":1}},"duration":{"secs":0,"nanos":1},"result":{"Ok":{"content":[{"type":"text","text":"3 left"},{"type":"image","data":"` + testFilesPixel + `","mimeType":"image/png"}],"isError":false}}}`,
				`model {"type":"function_call_output","call_id":"c1","output":"3 left"}`},
			want: []string{call("execute", "shop: stock", `{"server":"shop","tool":"stock","arguments":{"n":1}}`, "", ""),
				done + `,"content":[{"type":"content","content":` + testFilesText("3 left") + `},{"type":"content","content":{"type":"image","data":"` + testFilesPixel + `","mimeType":"image/png"}}]}`}},
		{name: "an MCP tool that failed",
			item:  `{"type":"McpToolCall","id":"c1","server":"shop","tool":"stock","arguments":null,"status":"failed","error":{"message":"no such shop"}}`,
			older: []string{`event {"type":"mcp_tool_call_end","call_id":"c1","invocation":{"server":"shop","tool":"stock","arguments":null},"result":{"Err":"no such shop"}}`},
			want:  []string{call("execute", "shop: stock", `{"server":"shop","tool":"stock","arguments":null}`, "", ""), failed + testFilesOut("no such shop")}},
		{name: "an MCP tool that says it failed",
			item:  `{"type":"McpToolCall","id":"c1","server":"shop","tool":"stock","arguments":{},"status":"failed","result":{"content":[{"type":"text","text":"closed"}],"isError":true}}`,
			older: []string{`event {"type":"mcp_tool_call_end","call_id":"c1","invocation":{"server":"shop","tool":"stock","arguments":{}},"result":{"Ok":{"content":[{"type":"text","text":"closed"}],"isError":true}}}`},
			want:  []string{call("execute", "shop: stock", `{"server":"shop","tool":"stock","arguments":{}}`, "", ""), failed + testFilesOut("closed")}},
		{name: "another tool",
			item:  `{"type":"DynamicToolCall","id":"c1","namespace":null,"tool":"weather","arguments":{"city":"Bern"},"status":"completed","content_items":[{"type":"inputText","text":"sun"},{"type":"inputImage","imageUrl":"data:image/png;base64,` + testFilesPixel + `"}],"success":true}`,
			older: exec("weather", `{"city":"Bern"}`, `[{"type":"input_text","text":"sun"},{"type":"input_image","image_url":"data:image/png;base64,`+testFilesPixel+`"}]`),
			want: []string{call("execute", "weather", `{"arguments":{"city":"Bern"}}`, "", ""),
				done + `,"content":[{"type":"content","content":` + testFilesText("sun") + `},{"type":"content","content":{"type":"image","data":"` + testFilesPixel + `","mimeType":"image/png"}}]}`}},
		{name: "a script of the model's",
			item: `{"type":"DynamicToolCall","id":"c1","tool":"exec","arguments":"text(1)","status":"failed","error":"boom"}`,
			older: []string{`model {"type":"custom_tool_call","id":"ctc_1","status":"completed","call_id":"c1","name":"exec","input":"text(1)"}`,
				`model {"type":"custom_tool_call_output","call_id":"c1","output":[{"type":"input_text","text":"Script failed\nWall time 0.1 seconds\nOutput:\n"},{"type":"input_text","text":"boom"}]}`},
			want: []string{call("execute", "exec", `{"arguments":"text(1)"}`, "", ""), failed + testFilesOut("boom")}},

		{name: "a web search",
			item:  `{"type":"WebSearch","id":"c1","query":"go 1.27","action":{"type":"search","query":"go 1.27"}}`,
			older: []string{`event {"type":"web_search_end","call_id":"c1","query":"go 1.27","action":{"type":"search","query":"go 1.27"}}`},
			want:  []string{call("search", "Web search: go 1.27", "", "", ""), done + "}"}},
		{name: "a web search of the extension",
			item: `{"type":"Extension","kind":"web.search","id":"c1","query":"","action":{"type":"search","query":null,"queries":["a","","b"]},"results":[{"type":"text_result","title":"A","url":"https://a.example/","snippet":"About a"},{"type":"other"}]}`,
			want: []string{call("search", "Web search: a, b", "", "", ""), done + testFilesOut("A\nhttps://a.example/\nAbout a")}},
		{name: "a page is opened",
			item:  `{"type":"Extension","kind":"web.search","id":"c1","query":"","action":{"type":"openPage","url":"https://a.example/"},"results":null}`,
			older: []string{`event {"type":"web_search_end","call_id":"c1","query":"","action":{"type":"open_page","url":"https://a.example/"}}`},
			want:  []string{call("search", "Open page: https://a.example/", "", "", ""), done + "}"}},
		{name: "something is looked for in a page",
			item:  `{"type":"Extension","kind":"web.search","id":"c1","query":"","action":{"type":"findInPage","url":"https://a.example/","pattern":"cart"}}`,
			older: []string{`event {"type":"web_search_end","call_id":"c1","query":"","action":{"type":"find_in_page","url":"https://a.example/","pattern":"cart"}}`},
			want:  []string{call("search", "Find in page for 'cart' in https://a.example/", "", "", ""), done + "}"}},
		{name: "a picture is looked at",
			item: `{"type":"ImageView","id":"c1","path":"file:///w/my%20cat.png"}`,
			want: []string{call("read", "View Image /w/my cat.png", "", `{"path":"/w/my cat.png"}`, ""), done + "}"}},
		{name: "a picture is made",
			item:  `{"type":"ImageGeneration","id":"c1","status":"generating","revised_prompt":"a cat","result":"` + testFilesPixel + `","saved_path":"/w/cat.png"}`,
			older: []string{`event {"type":"image_generation_end","call_id":"c1","status":"generating","revised_prompt":"a cat","result":"` + testFilesPixel + `"}`},
			want: []string{call("other", "Image generation", "", "", ""),
				done + `,"content":[{"type":"content","content":` + testFilesText("Revised prompt: a cat") + `},{"type":"content","content":{"type":"image","data":"` + testFilesPixel + `","mimeType":"image/png"}}]}`}},
		{name: "a picture is made by the extension",
			item: `{"type":"Extension","kind":"image_gen.generation","id":"c1","status":"failed","revisedPrompt":null,"fileId":"file_1","savedPath":"/w/cat.png"}`,
			want: []string{call("other", "Image generation", "", "", ""), failed + "}"}},
		{name: "a helper starts",
			item:  `{"type":"SubAgentActivity","id":"c1","kind":"started","agent_thread_id":"x","agent_path":"/root/fruit","model":null}`,
			older: []string{`event {"type":"sub_agent_activity","event_id":"c1","kind":"started","agent_thread_id":"x","agent_path":"/root/fruit"}`},
			want:  []string{call("other", "Start subagent fruit", "", "", ""), done + "}"}},
		{name: "a helper is done",
			item:  `{"type":"SubAgentActivity","id":"c1","kind":"completed","agent_thread_id":"x","agent_path":"/root/fruit"}`,
			older: []string{`event {"type":"item_completed","item":{"type":"SubAgentActivity","id":"c1","kind":"completed","agent_thread_id":"x","agent_path":"/root/fruit"}}`},
			want:  []string{call("other", "Complete subagent fruit", "", "", ""), done + "}"}},
		{name: "a helper is asked",
			item: `{"type":"CollabAgentToolCall","id":"c1","tool":"spawn_agent","status":"interrupted","sender_thread_id":"x","prompt":"Name a fruit"}`,
			want: []string{call("other", "spawnAgent", `{"prompt":"Name a fruit"}`, "", ""), failed + "}"}},

		{name: "the conversation is made shorter",
			item:      `{"type":"ContextCompaction","id":"cc1"}`,
			older:     []string{`event {"type":"context_compacted"}`},
			want:      []string{`compact:cc1 {"sessionUpdate":"compaction_update","compactionId":"cc1","status":"completed"}`},
			wantOlder: []string{`compact:HASH {"sessionUpdate":"compaction_update","compactionId":"HASH","status":"completed"}`}},
		{name: "a review starts",
			item:  `{"type":"EnteredReviewMode","id":"rv1","target":{"type":"uncommittedChanges"},"user_facing_hint":"changes"}`,
			older: []string{`event {"type":"entered_review_mode","item_id":"rv1","target":{"type":"uncommittedChanges"}}`},
			want:  []string{`sys:rv1 {"sessionUpdate":"notice","severity":"info","title":"Review started"}`}},
		{name: "a review ends",
			item:      `{"type":"ExitedReviewMode","id":"rv2","review_output":null}`,
			older:     []string{`event {"type":"exited_review_mode","review_output":null}`},
			want:      []string{`sys:rv2 {"sessionUpdate":"notice","severity":"info","title":"Review ended"}`},
			wantOlder: []string{`sys:HASH {"sessionUpdate":"notice","severity":"info","title":"Review ended"}`}},
		{name: "a reply is stopped",
			item:  `event {"type":"turn_aborted","turn_id":"turn-1","reason":"interrupted","started_at":1}`,
			older: []string{`event {"type":"turn_aborted","turn_id":"turn-1","reason":"interrupted"}`},
			want:  []string{`sys:turn-1:aborted {"sessionUpdate":"notice","severity":"info","title":"Interrupted"}`}},
		{name: "a reply makes room for another",
			item: `event {"type":"turn_aborted","turn_id":"turn-1","reason":"replaced"}`, older: []string{`event {"type":"turn_aborted","reason":"replaced"}`}},
		{name: "a reply ends well",
			item:  `event {"type":"task_complete","turn_id":"turn-1","last_agent_message":"Hi","error":null}`,
			older: []string{`event {"type":"task_complete","turn_id":"turn-1","last_agent_message":"Hi"}`}},
		{name: "a reply ends with an error",
			item:  `event {"type":"task_complete","turn_id":"turn-1","last_agent_message":null,"error":{"message":"You are out of messages.\nTry again at 5 pm.","codex_error_info":"usage_limit_exceeded"}}`,
			older: []string{`event {"type":"task_complete","turn_id":"turn-1","error":{"message":"You are out of messages.\nTry again at 5 pm."}}`},
			want:  []string{`sys:turn-1:error {"sessionUpdate":"notice","severity":"error","title":"You are out of messages.","description":"You are out of messages.\nTry again at 5 pm."}`}},
		{name: "a reply ends with a short error",
			item: `event {"type":"task_complete","turn_id":"turn-1","error":{"message":"No network."}}`,
			want: []string{`sys:turn-1:error {"sessionUpdate":"notice","severity":"error","title":"No network."}`}},
		{name: "turns are taken back",
			item:      `event {"type":"thread_rolled_back","num_turns":3}`,
			older:     []string{`event {"type":"thread_rolled_back","num_turns":3}`},
			want:      []string{`sys:HASH {"sessionUpdate":"notice","severity":"info","title":"The last 3 turns were taken back"}`},
			wantOlder: []string{`sys:HASH {"sessionUpdate":"notice","severity":"info","title":"The last 3 turns were taken back"}`}},
		{name: "one turn is taken back",
			item: `event {"type":"thread_rolled_back","num_turns":1}`,
			want: []string{`sys:HASH {"sessionUpdate":"notice","severity":"info","title":"The last turn was taken back"}`}},
		{name: "nothing to show",
			item:  `{"type":"Extension","kind":"clock.sleep","id":"c1","durationMs":5}`,
			older: []string{`event {"type":"token_count","info":null}`, `event {"type":"task_started","turn_id":"turn-2"}`, `event {"type":"thread_settings_applied"}`}},
		{name: "kinds that nobody knows yet",
			item: `{"type":"Dream","id":"c1","text":"sheep"}`, older: []string{`event {"type":"dream","text":"sheep"}`}},
		{name: "an id that no key can hold",
			item: `{"type":"AgentMessage","id":"a b","content":[{"type":"Text","text":"hi"}]}`,
			want: []string{"msg:HASH:0 " + testFilesAgent + testFilesText("hi") + `,"messageId":"HASH"}`}},
		{name: "fields of another shape",
			item: `{"type":"CommandExecution","id":"c1","command":"ls","cwd":7,"parsed_cmd":null,"status":"completed","aggregated_output":"a"}`,
			want: []string{call("execute", "CommandExecution", `{}`, "", ""), done + testFilesOut("a")}},
	} {
		check := func(t *testing.T, l *testFilesLog, want []string) {
			t.Helper()
			before := testFilesTail(t, l.String(), contract.TailCheckpoint{})
			for i := range want {
				want[i] = strings.ReplaceAll(want[i], "HASH", contract.SHA256Hex([]byte(strings.TrimSuffix(l.lines[len(l.lines)-1], "\n")))[:16])
			}
			testFilesSame(t, "events", testFilesSeen(t, before.Events), want)
		}
		t.Run(c.name, func(t *testing.T) {
			l := testFilesNew(false, testFilesSid, testFilesCwd)
			if event, ok := strings.CutPrefix(c.item, "event "); ok {
				l.event(event)
			} else {
				l.item(c.item)
			}
			check(t, l, slices.Clone(c.want))
		})
		if c.older == nil {
			continue
		}
		t.Run(c.name+", older", func(t *testing.T) {
			l := testFilesNew(true, testFilesSid, testFilesCwd)
			for _, line := range c.older {
				kind, payload, _ := strings.Cut(line, " ")
				l.add(map[string]string{"event": "event_msg", "model": "response_item"}[kind], payload)
			}
			want := c.want
			if c.wantOlder != nil {
				want = c.wantOlder
			}
			check(t, l, slices.Clone(want))
		})
	}
}

// Everything but events and, in an older session, the model's own lines gives nothing, and neither does what is no line.
func TestTailLeavesOut(t *testing.T) {
	for _, older := range []bool{false, true} {
		l := testFilesNew(older, testFilesSid, testFilesCwd).
			add("session_meta", `{"id":"`+testFilesOther+`","cwd":"/elsewhere","history_mode":"legacy"}`).
			add("world_state", `{"full":true,"state":{"text":"\"event_msg\""}}`).
			add("compacted", `{"message":"","replacement_history":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`).
			add("turn_context", `{"cwd":"/x","approval_policy":"never"}`).
			model(`{"type":"message","role":"developer","content":[{"type":"input_text","text":"rules"}]}`).
			model(`{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"ls\"}","call_id":"c9"}`).
			event(`null`).event(`{"type":"item_completed"}`).event(`{"type":"item_completed","item":null}`)
		l.lines = append(l.lines, "\n", "null\n", "7\n", `{"type":"event_msg","payload":{"type":"item_comp`+"\n", `"event_msg"`+"\n", `{"type":"event_msg"}`+"\n")
		if !older {
			l.model(`{"type":"function_call_output","call_id":"c9","output":"a.txt"}`)
		}
		if seen := testFilesSeen(t, testFilesTail(t, l.String(), contract.TailCheckpoint{}).Events); len(seen) > 0 {
			t.Errorf("older %v: %s", older, strings.Join(seen, "\n"))
		}
	}
}

// An event whose line has no time gets that of the line before it, also when that one was read earlier.
func TestTailWithoutATime(t *testing.T) {
	l := testFilesNew(false, testFilesSid, testFilesCwd).item(`{"type":"ContextCompaction","id":"cc1"}`)
	first := testFilesTail(t, l.String(), contract.TailCheckpoint{})
	data := l.String() + `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"ContextCompaction","id":"cc2"}}}` + "\n"
	for _, evs := range [][]contract.CanonicalEventInput{testFilesTail(t, data, contract.TailCheckpoint{}).Events[1:], testFilesTail(t, data, first.Checkpoint).Events} {
		if len(evs) != 1 || evs[0].EventKey != "compact:cc2" || evs[0].TS != first.Events[0].TS {
			t.Errorf("%+v", evs)
		}
	}
}

// testFilesTalk is a session with a bit of everything.
func testFilesTalk(older bool, cwd string) *testFilesLog {
	l := testFilesNew(older, testFilesSid, cwd).begin("turn-1", "on-request", "user", "read-only").says("u1", "Fix the cart, please")
	if older {
		l.event(`{"type":"agent_reasoning","text":"**One**"}`).event(`{"type":"agent_reasoning","text":"**Two**"}`).
			model(`{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"x"}`).
			model(`{"type":"function_call","name":"exec_command","arguments":`+testFilesJSON(`{"cmd":"cat a.go","workdir":`+testFilesJSON(cwd)+`}`)+`,"call_id":"c1"}`).
			model(`{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"make\"}","call_id":"c2"}`).
			add("token_usage_record", `{"usage":{}}`).
			model(`{"type":"function_call_output","call_id":"c2","output":"Exit code: 2\nWall time: 1 seconds\nOutput:\nno rule\n"}`).
			model(`{"type":"function_call_output","call_id":"c1","output":"Exit code: 0\nWall time: 0 seconds\nOutput:\npackage a\n"}`).
			model(`{"type":"custom_tool_call","call_id":"c3","name":"apply_patch","input":"*** Begin Patch"}`).
			event(`{"type":"patch_apply_end","call_id":"c3","success":true,"status":"completed","changes":{` + testFilesJSON(cwd+"/b.go") + `:{"type":"add","content":"b\n"},` + testFilesJSON(cwd+"/a.go") + `:{"type":"delete","content":"a\n"}}}`).
			model(`{"type":"custom_tool_call_output","call_id":"c3","output":"Exit code: 0\nWall time: 0 seconds\nOutput:\nok"}`)
	} else {
		url := "file://" + strings.ReplaceAll(strings.ReplaceAll(cwd, " ", "%20"), "ü", "%C3%BC")
		l.item(`{"type":"Reasoning","id":"rs_1","summary_text":["**One**","**Two**"],"raw_content":[]}`).
			item(`{"type":"CommandExecution","id":"c1","command":["/bin/zsh","-lc","cat a.go"],"cwd":"` + url + `","parsed_cmd":[{"type":"read","cmd":"cat a.go","name":"a.go","path":"a.go"}],"status":"completed","aggregated_output":"package a\n","exit_code":0}`).
			item(`{"type":"FileChange","id":"c3","changes":{` + testFilesJSON(cwd+"/b.go") + `:{"type":"add","content":"b\n"},` + testFilesJSON(cwd+"/a.go") + `:{"type":"delete","content":"a\n"}},"status":"completed"}`)
	}
	return l.answers("msg_1", "Done: "+cwd+"/b.go").end("turn-1").
		begin("turn-2", "on-request", "user", "workspace-write").says("u2", "Thanks <b>a lot</b> ü").answers("msg_2", "You're welcome.").
		event(`{"type":"turn_aborted","turn_id":"turn-2","reason":"interrupted"}`).
		item(`{"type":"Plan","id":"turn-2-plan","text":"1. Rest"}`)
}

// Two computers with other folders give the same keys and the same hashes, and no path of theirs.
func TestTailOnTwoDevices(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the two have paths of a Mac and of a server")
	}
	for _, older := range []bool{false, true} {
		var first []contract.CanonicalEventInput
		for _, home := range []string{"/Users/sam", "/data/home/luna"} {
			tok, err := agentstate.NewTokenizer(contract.PathProfile{Home: home, Spaces: map[string]string{"spc_1": home + "/dev"}, TmpRoot: "/tmp/x", UID: 501})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := tok.TokenizeFile("sessions/"+testFilesSid+"/transcript.jsonl", []byte(testFilesTalk(older, home+"/dev/my fün").String()))
			if err != nil {
				t.Fatal(err)
			}
			evs := testFilesTail(t, string(raw), contract.TailCheckpoint{}).Events
			seen := strings.Join(testFilesSeen(t, evs), "\n")
			if strings.Contains(seen, home) || !strings.Contains(seen, `"command":"cat a.go","cwd":"@@LF_SPACE:spc_1@@/my fün"`) {
				t.Errorf("older %v, the paths of %s:\n%s", older, home, seen)
			}
			if first == nil {
				first = evs
			} else if !slices.EqualFunc(first, evs, func(x, y contract.CanonicalEventInput) bool {
				return x.EventKey == y.EventKey && x.ContentHash == y.ContentHash && x.TS == y.TS
			}) {
				t.Errorf("older %v: another device gives\n%s\nnot\n%s", older, seen, strings.Join(testFilesSeen(t, first), "\n"))
			}
		}
	}
}

// testFilesPieces reads data as a tailer does that is asked at each of its bytes.
func testFilesPieces(t *testing.T, data string) (out []contract.CanonicalEventInput) {
	t.Helper()
	var cp contract.TailCheckpoint
	for size := range len(data) + 1 {
		r := testFilesTail(t, data[:size], cp)
		if r.Rewritten || r.Checkpoint.Offset < cp.Offset || r.Checkpoint.Offset > int64(size) {
			t.Fatalf("at byte %d: %+v", size, r)
		}
		if size > 0 && data[size-1] != '\n' && (len(r.Events) > 0 || r.Checkpoint.Offset != cp.Offset) {
			t.Fatalf("half a line at byte %d gave %d events", size, len(r.Events))
		}
		if at := r.Checkpoint.Offset; at > 0 && data[at-1] != '\n' {
			t.Fatalf("at byte %d the checkpoint is in the middle of a line", size)
		}
		out, cp = append(out, r.Events...), r.Checkpoint
	}
	return out
}

// A session that is read while it is written gives the events of the whole, whatever moment it is read at.
func TestTailAtEveryByte(t *testing.T) {
	stopped := testFilesNew(false, testFilesSid, testFilesCwd).begin("turn-1", "never", "user", "danger-full-access").says("u1", "Count").
		event(`{"type":"turn_aborted","turn_id":"turn-1","reason":"interrupted"}`).
		item(`{"type":"CommandExecution","id":"c1","command":["/bin/sh","-c","sleep 9"],"cwd":"file:///w","parsed_cmd":[],"status":"failed","aggregated_output":"begun\n","exit_code":-1}`)
	stopped.lines = append(stopped.lines, `{"timestamp":"2025-12-01T10:00:09.000Z","ordinal":9,"type":"event_msg","payl`+"\n") // a crash cut it
	stopped.begin("turn-2", "on-request", "user", "read-only").answers("msg_1", "Hello")
	for name, l := range map[string]*testFilesLog{"items": testFilesTalk(false, testFilesCwd), "older": testFilesTalk(true, testFilesCwd), "stopped": stopped} {
		data := l.String()
		whole := testFilesTail(t, data, contract.TailCheckpoint{})
		if whole.Checkpoint.Offset != int64(len(data)) || len(whole.Events) < 4 {
			t.Errorf("%s: %d events up to %d of %d", name, len(whole.Events), whole.Checkpoint.Offset, len(data))
		}
		testFilesSame(t, name, testFilesSeen(t, testFilesPieces(t, data)), testFilesSeen(t, whole.Events))
	}
}

// In an older session a message waits until the line with its id is there, and one that never gets an id has that of its
// line. What waits is not lost when the tailer starts again.
func TestTailWaitsForTheID(t *testing.T) {
	l := testFilesNew(true, testFilesSid, testFilesCwd).says("u1", "Hi")
	first := testFilesTail(t, l.String(), contract.TailCheckpoint{})
	l.event(`{"type":"agent_message","message":"Hello"}`)
	waits := testFilesTail(t, l.String(), first.Checkpoint)
	if len(waits.Events) != 0 || waits.Checkpoint.Offset != first.Checkpoint.Offset || waits.Checkpoint.TailHash != first.Checkpoint.TailHash {
		t.Fatalf("a message without its id: %+v", waits)
	}
	hash := contract.SHA256Hex([]byte(strings.TrimSuffix(l.lines[len(l.lines)-1], "\n")))[:16]
	with := *l
	with.lines = slices.Clone(l.lines)
	with.model(`{"type":"message","id":"msg_1","role":"assistant","content":[]}`)
	testFilesSame(t, "with an id", testFilesSeen(t, testFilesTail(t, with.String(), waits.Checkpoint).Events),
		[]string{"msg:msg_1:0 " + testFilesAgent + testFilesText("Hello") + `,"messageId":"msg_1"}`})
	for _, next := range []string{`{"type":"message","role":"assistant","content":[]}`, `{"type":"message","id":"u9","role":"user"}`, `{"type":"reasoning","id":"rs_1"}`} {
		without := *l
		without.lines = slices.Clone(l.lines)
		without.model(next)
		testFilesSame(t, "without one", testFilesSeen(t, testFilesTail(t, without.String(), waits.Checkpoint).Events),
			[]string{"msg:" + hash + ":0 " + testFilesAgent + testFilesText("Hello") + `,"messageId":"` + hash + `"}`})
	}
	// A thought right before the message has its own wait.
	l.event(`{"type":"agent_reasoning","text":"hm"}`).model(`{"type":"reasoning","id":"rs_1"}`)
	testFilesSame(t, "one after the other", testFilesSeen(t, testFilesTail(t, l.String(), waits.Checkpoint).Events), []string{
		"msg:" + hash + ":0 " + testFilesAgent + testFilesText("Hello") + `,"messageId":"` + hash + `"}`,
		"msg:rs_1:0 " + testFilesThought + testFilesText("hm") + `,"messageId":"rs_1"}`})
}

// The parts of a message that comes in several lines are counted on, also after a restart.
func TestTailCountsParts(t *testing.T) {
	l := testFilesNew(false, testFilesSid, testFilesCwd)
	var cp contract.TailCheckpoint
	var keys []string
	for i := range 3 {
		l.answers("msg_1", fmt.Sprint("part ", i)).answers(fmt.Sprint("msg_other_", i), "x")
		r := testFilesTail(t, l.String(), cp)
		for _, ev := range r.Events {
			keys = append(keys, ev.EventKey)
		}
		cp = r.Checkpoint
	}
	testFilesSame(t, "keys", keys, []string{"msg:msg_1:0", "msg:msg_other_0:0", "msg:msg_1:1", "msg:msg_other_1:0", "msg:msg_1:2", "msg:msg_other_2:0"})
	for i := range 1000 {
		l.answers(fmt.Sprint("msg_many_", i), "x")
	}
	if cp = testFilesTail(t, l.String(), cp).Checkpoint; len(cp.State) > 4096 {
		t.Errorf("a checkpoint of %d bytes", len(cp.State))
	}
}

// A call of an older session that never got an output does not stay in the checkpoint for ever.
func TestTailForgetsCallsWithoutAnOutput(t *testing.T) {
	l := testFilesNew(true, testFilesSid, testFilesCwd)
	for i := range tailCallsKept + 5 {
		l.model(fmt.Sprintf(`{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"ls %d\"}","call_id":"c%d"}`, i, i))
	}
	l.model(`{"type":"function_call_output","call_id":"c4","output":"x"}`).model(fmt.Sprintf(`{"type":"function_call_output","call_id":"c%d","output":"y"}`, tailCallsKept))
	r := testFilesTail(t, l.String(), contract.TailCheckpoint{})
	seen := testFilesSeen(t, r.Events)
	if len(seen) != 2 || !strings.Contains(seen[0], fmt.Sprintf(`"title":"ls %d"`, tailCallsKept)) {
		t.Errorf("events %q", seen)
	}
	var st tailState
	if err := json.Unmarshal(r.Checkpoint.State, &st); err != nil || len(st.Calls) != tailCallsKept-1 {
		t.Errorf("%d calls wait: %v", len(st.Calls), err)
	}
}

// A file that is no longer the one a checkpoint was taken of is read again from its start.
func TestTailOfAnotherFile(t *testing.T) {
	for _, older := range []bool{false, true} {
		l := testFilesTalk(older, testFilesCwd)
		data := l.String()
		all := testFilesTail(t, data, contract.TailCheckpoint{})
		again := testFilesTail(t, data, all.Checkpoint)
		if again.Rewritten || len(again.Events) != 0 || again.Checkpoint.Offset != all.Checkpoint.Offset || again.Checkpoint.TailHash != all.Checkpoint.TailHash ||
			string(again.Checkpoint.State) != string(all.Checkpoint.State) {
			t.Errorf("the same file again: %+v", again)
		}
		shorter := strings.TrimSuffix(data, l.lines[len(l.lines)-1])
		got := testFilesTail(t, shorter, all.Checkpoint)
		if !got.Rewritten {
			t.Error("a shorter file passes for the same")
		}
		testFilesSame(t, "a shorter file", testFilesSeen(t, got.Events), testFilesSeen(t, testFilesTail(t, shorter, contract.TailCheckpoint{}).Events))
		other := strings.Replace(data, "You're welcome.", "You're Welcome.", 1)
		if got := testFilesTail(t, other, all.Checkpoint); !got.Rewritten || len(got.Events) != len(all.Events) {
			t.Errorf("another file of the same length: rewritten %v, %d events", got.Rewritten, len(got.Events))
		}
		broken := all.Checkpoint
		broken.State = json.RawMessage(`{"parts":`)
		if got := testFilesTail(t, data, broken); len(got.Events) != len(all.Events) {
			t.Errorf("a broken checkpoint: %d events", len(got.Events))
		}
	}
	if _, err := rolloutTail(strings.NewReader("abc"), 9, contract.TailCheckpoint{Offset: 8, TailHash: "x"}); !contract.IsCode(err, contract.CodeInternal) {
		t.Errorf("a file that ends too early: %v", err)
	}
}

// A line has no limit: a picture makes one of megabytes.
func TestTailOfALongLine(t *testing.T) {
	picture := strings.Repeat("iVBORw0K", 3<<20/8)
	l := testFilesNew(false, testFilesSid, testFilesCwd).
		item(`{"type":"UserMessage","id":"u1","content":[{"type":"image","image_url":"data:image/png;base64,`+picture+`"}]}`).answers("msg_1", "A cat.")
	seen := testFilesSeen(t, testFilesTail(t, l.String(), contract.TailCheckpoint{}).Events)
	if len(seen) != 2 || seen[0] != "msg:u1:0 "+testFilesUser+`{"type":"image","data":"`+picture+`","mimeType":"image/png"},"messageId":"u1"}` {
		t.Errorf("%d events", len(seen))
	}
}
