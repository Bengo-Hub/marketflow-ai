package rag

import "strings"

// The agent system prompts are written for the signed-in owner: they name private tools
// (query_service_data, create_campaign, check_integrations...) and course chains that start with
// them. The public widget offers only the public allowlist (agent.PublicTool), so a visitor's run
// that followed the prompt called a tool that was not in the request and Groq refused the whole
// call (22 December 2026: "Tool call validation failed ... query_service_data", and the visitor got
// "I don't have the current course list"). publicToolRule closes the prompt with the tools this
// run really has, and says the knowledge base holds what the private tools would have fetched.

// publicToolRule is the prompt block for a public run: the tools it has, by name, and that no
// other tool exists here. No tools at all gives the same block with none listed.
func publicToolRule(names []string) string {
	list, kb := "none", false
	if len(names) > 0 {
		list = strings.Join(names, ", ")
	}
	for _, n := range names {
		kb = kb || n == "kb_search"
	}
	lookup := "- Courses, services, prices and schedules: answer from what you were given above."
	if kb {
		lookup = "- Courses, services, prices and schedules: search the knowledge base (kb_search) instead of a live lookup."
	}
	return `

TOOLS IN THIS CHAT (a public visitor; these replace the tool list above):
- You can call only: ` + list + `.
- Every other tool named above (for example query_service_data, create_campaign, check_integrations, create_funnel, calculate_ad_cost) does not exist in this chat. Never call it, and never tell the visitor about it.
` + lookup + ` If that has no answer, say so plainly and offer the business's contact once.`
}
