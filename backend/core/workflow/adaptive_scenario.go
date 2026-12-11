package workflow

import (
	"fmt"
	"regexp"
	"strings"
)

var adaptiveScenarioWorkflowHeading = regexp.MustCompile(`(?m)^##[\t ]+工作流程[\t ]*\r?$`)
var adaptiveScenarioSectionHeading = regexp.MustCompile(`(?m)^##[\t ]+`)
var adaptiveScenarioStructuredHeading = regexp.MustCompile(`(?m)^##[\t ]+(场景描述|注意事项)[\t ]*\r?$`)

// Keep authored documentation intact while adding the new node's description
// in the same structure consumed by the shared workflow editor. Instructions
// are quoted so headings inside a model response cannot split the document.
func documentAdaptiveInsertion(scenario string, op adaptiveOperation) string {
	label := strings.Join(strings.Fields(op.StepLabel), " ")
	if label == "" {
		label = op.StepID
	}
	quote := func(s string) string {
		return "> " + strings.ReplaceAll(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")), "\n", "\n> ")
	}
	section := fmt.Sprintf("### %s（%s）\n\n%s\n\n%s\n\n", op.StepID, label, quote(op.Description), quote(op.Instruction))
	if heading := adaptiveScenarioWorkflowHeading.FindStringIndex(scenario); heading != nil {
		end := len(scenario)
		if next := adaptiveScenarioSectionHeading.FindStringIndex(scenario[heading[1]:]); next != nil {
			end = heading[1] + next[0]
		}
		// Keep documentation in flow order when the successor has a section.
		successor := regexp.MustCompile(`(?m)^###[\t ]+` + regexp.QuoteMeta(op.Before) + `([（\t ]|\r?$)`)
		if next := successor.FindStringIndex(scenario[heading[1]:end]); next != nil {
			end = heading[1] + next[0]
		}
		return scenario[:end] + "\n\n" + section + scenario[end:]
	}
	if strings.TrimSpace(scenario) != "" && !adaptiveScenarioStructuredHeading.MatchString(scenario) {
		// Without this wrapper the editor would discard a free-form overview
		// once the first structured workflow section was added.
		scenario = "## 场景描述\n\n" + scenario
	}
	return scenario + "\n\n## 工作流程\n\n" + section
}
