package handover

// What the tests of the text look at.
const (
	HandoverStart, HandoverEnd                  = handoverStart, handoverEnd
	ContinuationStart, MovedStart, RestartStart = continuationStart, movedStart, restartStart
	RecordStart, RecordEnd                      = recordStart, recordEnd
	MarkEvent, MarkOutput                       = markEvent, markOutput
)

var (
	Quote    = quote
	DiffText = diffText
)

// CallResult is what the text says of a tool that wrote output.
func CallResult(output string) string { return (&toolCall{output: output}).result() }
