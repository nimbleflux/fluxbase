package ai

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The supervisor writes one sub-question per routed agent; until they were
// delivered, those only decorated the plan event — "propose the trip-create
// chip" never reached the agent that had to do it.
func TestSpecialistUserMessage_DeliversThePlanTask(t *testing.T) {
	state := NewState()
	state.SetUserMessage("Plan a trip to Paris with me.")
	state.Set(SupervisorPlanKey, &SupervisorPlan{
		Route: []string{"web", "action"},
		SubQuestions: []string{
			"Research current opening hours and events.",
			"Propose the trip-create chip with concrete dates and a day-by-day itinerary.",
		},
	})

	web := specialistUserMessage(state, "web")
	assert.Contains(t, web, "Plan a trip to Paris with me.")
	assert.Contains(t, web, "Research current opening hours and events.")
	assert.NotContains(t, web, "trip-create chip")

	action := specialistUserMessage(state, "action")
	assert.Contains(t, action, "Plan a trip to Paris with me.")
	assert.Contains(t, action, "Propose the trip-create chip")

	// An agent the route does not name gets the message as written.
	unrouted := specialistUserMessage(state, "kb")
	assert.Equal(t, "Plan a trip to Paris with me.", unrouted)
}

func TestSpecialistUserMessage_WithoutAPlan(t *testing.T) {
	state := NewState()
	state.SetUserMessage("Hello")

	assert.Equal(t, "Hello", specialistUserMessage(state, "action"))

	state.Set(SupervisorPlanKey, nil)
	assert.Equal(t, "Hello", specialistUserMessage(state, "action"))

	// A route without a task for this agent, or an empty task, changes nothing.
	state.Set(SupervisorPlanKey, &SupervisorPlan{
		Route:        []string{"action"},
		SubQuestions: []string{"  "},
	})
	assert.Equal(t, "Hello", specialistUserMessage(state, "action"))

	state.Set(SupervisorPlanKey, &SupervisorPlan{
		Route: []string{"action"},
	})
	assert.Equal(t, "Hello", specialistUserMessage(state, "action"))
}
