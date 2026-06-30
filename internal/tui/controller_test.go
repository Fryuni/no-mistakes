package tui

import (
	"reflect"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/kunchenguid/no-mistakes/internal/ipc"
	"github.com/kunchenguid/no-mistakes/internal/types"
)

type fakeTUIController struct {
	responds      []ipc.RespondParams
	cancelRunIDs  []string
	subscribeIDs  []string
	rerunRequests []ipc.RerunParams
	rerunResult   *ipc.RunInfo
	events        chan ipc.Event
	cancelled     bool
}

func newFakeTUIController() *fakeTUIController {
	return &fakeTUIController{events: make(chan ipc.Event, 1)}
}

func (c *fakeTUIController) Respond(params *ipc.RespondParams) error {
	c.responds = append(c.responds, *params)
	return nil
}

func (c *fakeTUIController) CancelRun(runID string) error {
	c.cancelRunIDs = append(c.cancelRunIDs, runID)
	return nil
}

func (c *fakeTUIController) Subscribe(runID string) (<-chan ipc.Event, func(), error) {
	c.subscribeIDs = append(c.subscribeIDs, runID)
	return c.events, func() { c.cancelled = true }, nil
}

func (c *fakeTUIController) Rerun(repoID, branch string) (*ipc.RunInfo, error) {
	c.rerunRequests = append(c.rerunRequests, ipc.RerunParams{RepoID: repoID, Branch: branch})
	return c.rerunResult, nil
}

func controllerTestRun() *ipc.RunInfo {
	run := testRun()
	run.Steps = []ipc.StepResultInfo{
		{ID: "s1", RunID: run.ID, StepName: types.StepReview, StepOrder: 1, Status: types.StepStatusAwaitingApproval},
	}
	return run
}

func TestModelWithController_ApprovalKeyRespondsWithoutSocketOrClient(t *testing.T) {
	controller := newFakeTUIController()
	run := controllerTestRun()
	m := NewModelWithController(controller, run)
	if m.client != nil {
		t.Fatal("expected controller-backed model to avoid concrete ipc client")
	}
	if m.socketPath != "" {
		t.Fatalf("expected controller-backed model to avoid socket path, got %q", m.socketPath)
	}

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if cmd == nil {
		t.Fatal("expected approval key to return respond command")
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("expected respond command to succeed without message, got %#v", msg)
	}

	want := []ipc.RespondParams{{RunID: run.ID, Step: types.StepReview, Action: types.ActionApprove}}
	if !reflect.DeepEqual(controller.responds, want) {
		t.Fatalf("responds = %#v, want %#v", controller.responds, want)
	}
}

func TestModelWithController_AutoYoloRespondsWithoutSocketOrClient(t *testing.T) {
	controller := newFakeTUIController()
	run := controllerTestRun()
	m := NewModelWithController(controller, run)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if cmd == nil {
		t.Fatal("expected enabling yolo to return respond command for awaiting step")
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("expected yolo respond command to succeed without message, got %#v", msg)
	}

	want := []ipc.RespondParams{{RunID: run.ID, Step: types.StepReview, Action: types.ActionApprove}}
	if !reflect.DeepEqual(controller.responds, want) {
		t.Fatalf("responds = %#v, want %#v", controller.responds, want)
	}
}

func TestModelWithController_AbortCancelsRunWithoutSocketOrClient(t *testing.T) {
	controller := newFakeTUIController()
	run := controllerTestRun()
	m := NewModelWithController(controller, run)

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if cmd != nil {
		t.Fatal("expected first abort key to only arm confirmation")
	}
	m = updated.(Model)

	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if cmd == nil {
		t.Fatal("expected confirmed abort to return cancel command")
	}
	if msg := cmd(); msg != nil {
		t.Fatalf("expected cancel command to succeed without message, got %#v", msg)
	}

	want := []string{run.ID}
	if !reflect.DeepEqual(controller.cancelRunIDs, want) {
		t.Fatalf("cancelRunIDs = %#v, want %#v", controller.cancelRunIDs, want)
	}
}

func TestModelWithController_SubscribeProvidesEventsWithoutSocket(t *testing.T) {
	controller := newFakeTUIController()
	run := controllerTestRun()
	m := NewModelWithController(controller, run)
	if m.client != nil {
		t.Fatal("expected controller-backed model to avoid concrete ipc client")
	}
	if m.socketPath != "" {
		t.Fatalf("expected controller-backed model to avoid socket path, got %q", m.socketPath)
	}

	cmd := m.Init()
	if cmd == nil {
		t.Fatal("expected init to subscribe through controller")
	}
	msg := cmd()
	connected, ok := msg.(connectedMsg)
	if !ok {
		t.Fatalf("expected connectedMsg, got %T", msg)
	}
	if !reflect.DeepEqual(controller.subscribeIDs, []string{run.ID}) {
		t.Fatalf("subscribeIDs = %#v, want [%q]", controller.subscribeIDs, run.ID)
	}
	if connected.events != controller.events {
		t.Fatal("expected connected message to carry controller event channel")
	}
	connected.cancelSub()
	if !controller.cancelled {
		t.Fatal("expected connected message to carry controller cancel function")
	}

	updated, _ := m.Update(connected)
	m = updated.(Model)
	if m.events != controller.events {
		t.Fatal("expected model to keep controller event stream")
	}

	status := string(types.RunCompleted)
	controller.events <- ipc.Event{Type: ipc.EventRunCompleted, Status: &status}
	eventCmd := m.waitForEvent()
	if eventCmd == nil {
		t.Fatal("expected wait command for controller event stream")
	}
	msg = eventCmd()
	event, ok := msg.(eventMsg)
	if !ok {
		t.Fatalf("expected eventMsg from controller event stream, got %T", msg)
	}
	if event.event.Type != ipc.EventRunCompleted {
		t.Fatalf("event type = %s, want %s", event.event.Type, ipc.EventRunCompleted)
	}
}

func TestModelWithController_RerunUsesControllerWithoutSocketOrClient(t *testing.T) {
	controller := newFakeTUIController()
	run := controllerTestRun()
	run.Status = types.RunFailed
	run.Error = ptr("test failed")
	controller.rerunResult = testRun()
	controller.rerunResult.ID = "run-002"
	controller.rerunResult.Status = types.RunRunning

	m := NewModelWithController(controller, run)
	if m.client != nil {
		t.Fatal("expected controller-backed model to avoid concrete ipc client")
	}
	if m.socketPath != "" {
		t.Fatalf("expected controller-backed model to avoid socket path, got %q", m.socketPath)
	}

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if cmd == nil {
		t.Fatal("expected rerun key to return controller rerun command")
	}
	m = updated.(Model)
	if !m.rerunPending {
		t.Fatal("expected rerun to become pending")
	}
	msg := cmd()
	started, ok := msg.(rerunStartedMsg)
	if !ok {
		t.Fatalf("expected rerunStartedMsg, got %T", msg)
	}
	if started.run != controller.rerunResult {
		t.Fatal("expected rerun message to carry controller result")
	}

	want := []ipc.RerunParams{{RepoID: run.RepoID, Branch: run.Branch}}
	if !reflect.DeepEqual(controller.rerunRequests, want) {
		t.Fatalf("rerunRequests = %#v, want %#v", controller.rerunRequests, want)
	}
}
