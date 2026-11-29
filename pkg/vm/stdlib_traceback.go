package vm

import (
	"fmt"
	"strings"

	"github.com/servusdei2018/fython/pkg/val"
)

// FormatException formats a Python exception Value and its __traceback__ chain into a human-readable traceback string.
func (vm *VM) FormatException(exc val.Value) string {
	if exc.IsNone() || exc.HeaderPtr() == nil {
		return ""
	}
	tb := val.NoneVal()
	if exc.IsInstance() {
		tb, _ = exc.AsInstance().GetAttr(nameTraceback)
	}
	var sb strings.Builder
	sb.WriteString("Traceback (most recent call last):\n")
	for _, l := range formatTracebackChain(tb) {
		sb.WriteString(l)
	}
	sb.WriteString(formatExceptionMessage(&vm.execCtx, exc))
	return sb.String()
}

func formatTracebackChain(tbVal val.Value) []string {
	var lines []string
	curr := tbVal
	for !curr.IsNone() && curr.IsTraceback() {
		tb := curr.AsTraceback()
		fnName, fileName := tracebackNodeLocation(tb)
		lines = append(lines, fmt.Sprintf("  File \"%s\", line %d, in %s\n", fileName, tb.LineNo, fnName))
		curr = tb.Next
	}
	return lines
}

// tracebackNodeLocation resolves (func, file) for a traceback node without
// materializing lazy frames: eager nodes read f.CO, lazy nodes read Code.
func tracebackNodeLocation(tb *val.PyTraceback) (fnName, fileName string) {
	fnName, fileName = "<unknown>", "<unknown>"
	code := tb.Code
	if frameVal := tb.Frame; frameVal.IsFrame() {
		if f := frameVal.AsFrame(); f.CO.HeaderPtr() != nil {
			code = f.CO
		}
	}
	if val.CodeInspectorHook != nil && !code.IsNone() && code.HeaderPtr() != nil {
		fnName = val.CodeInspectorHook.QualName(code)
		fileName = val.CodeInspectorHook.FileName(code)
	}
	return fnName, fileName
}

func formatExceptionMessage(ctx *val.ExecContext, exc val.Value) string {
	typeName := "Exception"
	if exc.Type() != nil {
		typeName = exc.Type().Name
	}
	msg := ""
	if exc.IsInstance() {
		if argsVal, ok := val.ExceptionArgs(exc.AsInstance()); ok && argsVal.IsTuple() {
			items := argsVal.AsTuple().Items
			if len(items) == 1 {
				msg = items[0].String()
			} else if len(items) > 1 {
				msg = argsVal.String()
			}
		}
	}
	if msg == "" && !exc.IsInstance() {
		msg = exc.String()
	}
	var sb strings.Builder
	if msg != "" {
		fmt.Fprintf(&sb, "%s: %s\n", typeName, msg)
	} else {
		sb.WriteString(typeName + "\n")
	}
	// PEP 678 notes are rendered on their own lines below the exception.
	for _, note := range exceptionNotes(exc) {
		sb.WriteString(note)
		sb.WriteString("\n")
	}
	return sb.String()
}

// exceptionNotes returns the PEP 678 notes attached to an exception.
func exceptionNotes(exc val.Value) []string {
	if !exc.IsInstance() {
		return nil
	}
	notesVal, ok := exc.AsInstance().GetAttr(nameNotes)
	if !ok || !notesVal.IsList() {
		return nil
	}
	var notes []string
	for _, item := range notesVal.AsList().Items {
		if item.IsAnyString() {
			notes = append(notes, item.AsString())
		}
	}
	return notes
}
