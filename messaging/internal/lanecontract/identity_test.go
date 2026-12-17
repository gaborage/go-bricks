package lanecontract

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/gaborage/go-bricks/messaging/internal/delivery"
)

// actionRecordLine builds an outcome line that is a well-formed action record
// for lane and body, except for the result code it carries.
func actionRecordLine(lane *Lane, body []byte, resultCode string) *LogLine {
	line := &LogLine{Fields: [][2]string{
		{fieldLogType, "action"},
		{fieldResultCode, resultCode},
		{fieldAction, "consume:" + lane.Destination},
		{attrBodySize, strconv.Itoa(len(body))},
	}}
	for _, key := range counterKeys {
		line.Fields = append(line.Fields, [2]string{key, "0"})
	}
	return line
}

func TestAssertActionRecordFollowsTheOutcome(t *testing.T) {
	tests := []struct {
		name       string
		outcome    delivery.Outcome
		resultCode string
		wantFail   bool
	}{
		{name: "success_with_info", outcome: delivery.Succeeded, resultCode: "INFO"},
		{name: "failure_with_error", outcome: delivery.HandlerError, resultCode: "ERROR"},
		{name: "panic_with_error", outcome: delivery.Panicked, resultCode: "ERROR"},
		{name: "success_with_error", outcome: delivery.Succeeded, resultCode: "ERROR", wantFail: true},
		{name: "failure_with_info", outcome: delivery.HandlerError, resultCode: "INFO", wantFail: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lane := &Lane{Destination: "orders"}
			scenario := &Scenario{Outcome: tt.outcome, Body: []byte("payload")}
			line := actionRecordLine(lane, scenario.Body, tt.resultCode)

			var failures strings.Builder
			assertActionRecord(&recordingT{out: &failures}, lane, scenario, line)

			if tt.wantFail {
				assert.Contains(t, failures.String(), "result_code",
					"a result code that does not follow the outcome must fail the contract")
				return
			}
			assert.Empty(t, failures.String(), "a conforming action record must pass the contract")
		})
	}
}
