package ai

import (
	"strings"
)

// specialistUserMessage wraps the user's message with the routing plan's
// task for this agent.
//
// The supervisor writes one sub-question per routed agent ("propose the
// trip-create chip with concrete dates…"), but until now they only
// decorated the plan event — the specialists never saw theirs. The task
// that steers which specialist produces the actionable proposal therefore
// never reached it, and whether a chip was proposed at all was luck.
//
// Sub-questions are positional, as the supervisor's output format defines:
// route[i] pairs with sub_questions[i].
func specialistUserMessage(state *State, agentName string) string {
	userMsg := state.UserMessage()
	plan, ok := state.Get(SupervisorPlanKey)
	if !ok {
		return userMsg
	}
	supervisorPlan, ok := plan.(*SupervisorPlan)
	if !ok || supervisorPlan == nil {
		return userMsg
	}
	for i, routed := range supervisorPlan.Route {
		if routed != agentName || i >= len(supervisorPlan.SubQuestions) {
			continue
		}
		task := strings.TrimSpace(supervisorPlan.SubQuestions[i])
		if task == "" {
			return userMsg
		}
		return userMsg + "\n\nYour task for this turn (from the routing plan): " + task
	}
	return userMsg
}
