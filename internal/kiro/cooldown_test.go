package kiro

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/wire"
)

// Hold the first request at the host boundary. The test decides exactly when
// its response arrives relative to a later request, without wall-clock sleeps.
func holdFirstRequest(t *testing.T, status int) (*fakeClock, *atomic.Int32, func() wire.Envelope) {
	t.Helper()
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
			if status != 200 {
				return &hostapi.HTTPResponse{StatusCode: status, Body: []byte("SUSPENDED")}, nil
			}
		}
		return &hostapi.HTTPResponse{StatusCode: 200, Body: eventFrame("assistantResponseEvent", `{"content":"ok"}`)}, nil
	})
	clock := newFakeClock().install(t)
	payload, err := json.Marshal(execRequest(pingRequest))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var out []byte
	var execErr error
	go func() {
		defer close(done)
		out, execErr = handleExecute(payload)
	}()
	finish := func() wire.Envelope {
		select {
		case <-release:
		default:
			close(release)
		}
		<-done
		if execErr != nil {
			t.Fatal(execErr)
		}
		return decodeEnvelope(t, out)
	}
	t.Cleanup(func() { finish() })
	select {
	case <-entered:
	case <-done:
		t.Fatal("first request did not reach host")
	}
	return clock, &calls, finish
}

func bufferedStatus(t *testing.T) int {
	t.Helper()
	payload, err := json.Marshal(execRequest(pingRequest))
	if err != nil {
		t.Fatal(err)
	}
	out, err := handleExecute(payload)
	if err != nil {
		t.Fatal(err)
	}
	env := decodeEnvelope(t, out)
	if env.OK {
		return 200
	}
	return env.Error.HTTPStatus
}

func TestCooldownLateResponse(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		status                      int
		midnight, stream, noSuccess bool
	}{
		{"monthly reset", 402, true, false, false},
		{"reset without another request", 402, true, false, true},
		{"same day recovery", 402, false, false, false},
		{"stream confirmed recovery", 403, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stubStream(t, &streamStub{status: 200, reads: []hostapi.StreamChunk{{Payload: eventFrame("assistantResponseEvent", `{"content":"ok"}`), Done: true}}})
			clock, calls, finish := holdFirstRequest(t, tc.status)
			clock.now = clock.now.Add(3 * time.Second)
			if tc.midnight {
				clock.now = nextUTCMidnight(clock.now)
			}
			if !tc.noSuccess {
				if tc.stream {
					if !streamCall(t, pingRequest).OK || waitClosed(t, s) != "" {
						t.Fatal("later stream failed")
					}
				} else if bufferedStatus(t) != 200 {
					t.Fatal("later request failed")
				}
			}
			if first := finish(); first.Error == nil || first.Error.HTTPStatus != tc.status {
				t.Fatalf("original failure lost: %s", first.Result)
			}
			clock.now = clock.now.Add(3 * time.Second)
			before := calls.Load()
			if got := bufferedStatus(t); got != 200 || calls.Load() != before+1 {
				t.Fatalf("stale response parked the credential: got HTTP %d", got)
			}
		})
	}
}

func TestCooldownQueuedRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		stream bool
	}{
		{"buffered suspension", 403, false}, {"stream monthly limit", 402, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stubStream(t, &streamStub{status: 200})
			clock, calls, finish := holdFirstRequest(t, tc.status)
			slept := false
			limiter.sleep = func(wait time.Duration) {
				slept = true
				if env := finish(); env.Error == nil || env.Error.HTTPStatus != tc.status {
					t.Fatal("wrong upstream failure")
				}
				clock.now = clock.now.Add(wait)
			}
			var got int
			if tc.stream {
				env := streamCall(t, pingRequest)
				if env.OK {
					waitClosed(t, s)
					got = 200
				} else {
					got = env.Error.HTTPStatus
				}
			} else {
				got = bufferedStatus(t)
			}
			if !slept || got != tc.status || calls.Load() != 1 || len(s.ended) != 0 {
				t.Fatalf("queued request escaped cooldown: status=%d HTTP calls=%d streams=%d", got, calls.Load(), len(s.ended))
			}
		})
	}
}

func TestCooldownOlderSuccessPreservesNewerSuspension(t *testing.T) {
	s := stubStream(t, &streamStub{status: 403, reads: []hostapi.StreamChunk{{Payload: []byte("SUSPENDED"), Done: true}}})
	clock, calls, finish := holdFirstRequest(t, 200)
	clock.now = clock.now.Add(3 * time.Second)
	if env := streamCall(t, pingRequest); env.Error == nil || env.Error.HTTPStatus != 403 || len(s.ended) != 1 {
		t.Fatal("stream did not report suspension")
	}
	if !finish().OK {
		t.Fatal("first request failed")
	}
	if bufferedStatus(t) != 403 || calls.Load() != 1 {
		t.Fatal("stale success removed suspension")
	}
}

func TestCooldownFailedStreamDoesNotRestoreCredential(t *testing.T) {
	s := stubStream(t, &streamStub{status: 200, reads: []hostapi.StreamChunk{{Error: "interrupted"}}})
	clock, calls, finish := holdFirstRequest(t, 402)
	clock.now = clock.now.Add(3 * time.Second)
	if !streamCall(t, pingRequest).OK || !strings.Contains(waitClosed(t, s), "interrupted") {
		t.Fatal("stream should fail after HTTP 200")
	}
	finish()
	if bufferedStatus(t) != 402 || calls.Load() != 1 {
		t.Fatal("interrupted stream counted as recovery")
	}
}

func TestCooldownOptOutDoesNotLeaveAPark(t *testing.T) {
	calls := stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		return &hostapi.HTTPResponse{StatusCode: 402}, nil
	})
	req := execRequest(pingRequest)
	req.StorageJSON = []byte(strings.Replace(kiroRsSocial, `{`, `{"disable_cooling":true,`, 1))
	payload, _ := json.Marshal(req)
	out, err := handleExecute(payload)
	if err != nil || decodeEnvelope(t, out).OK {
		t.Fatal("expected upstream rejection")
	}
	if bufferedStatus(t) != 402 || len(*calls) != 2 {
		t.Fatal("cooling opt-out left a hidden park")
	}
}

// Neither an empty HTTP 200 nor a stream that fails in-band proves recovery.
func TestCooldownEmptyResponseDoesNotRestoreCredential(t *testing.T) {
	for _, mode := range []string{"buffered", "stream"} {
		t.Run(mode, func(t *testing.T) {
			s := stubStream(t, &streamStub{status: 200, reads: []hostapi.StreamChunk{{Done: true}}})
			clock, _, finish := holdFirstRequest(t, 402)
			clock.now = clock.now.Add(3 * time.Second)
			if mode == "stream" {
				if !streamCall(t, pingRequest).OK || !strings.Contains(waitClosed(t, s), "empty kiro event stream") {
					t.Fatal("expected an empty upstream stream")
				}
			} else {
				// The first host callback has already entered and is waiting for release.
				orig := hostHTTPDo
				hostHTTPDo = func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
					return &hostapi.HTTPResponse{StatusCode: 200}, nil
				}
				status := bufferedStatus(t)
				hostHTTPDo = orig
				if status != 502 {
					t.Fatalf("empty body returned HTTP %d", status)
				}
			}
			finish()
			if got := bufferedStatus(t); got != 402 {
				t.Fatalf("empty 200 removed a real cooldown: HTTP %d", got)
			}
		})
	}
}

func TestCooldownNewerStreamCompletesAfterOlderFailure(t *testing.T) {
	s := stubStream(t, &streamStub{status: 200})
	clock, calls, finish := holdFirstRequest(t, 402)
	clock.now = clock.now.Add(3 * time.Second)
	entered := make(chan struct{})
	resume := make(chan struct{})
	hostStreamRead = func(string) (hostapi.StreamChunk, error) {
		close(entered)
		<-resume
		return hostapi.StreamChunk{Payload: eventFrame("assistantResponseEvent", `{"content":"ok"}`), Done: true}, nil
	}
	if !streamCall(t, pingRequest).OK {
		t.Fatal("failed to open stream")
	}
	<-entered
	finish()
	during := bufferedStatus(t)
	close(resume)
	if msg := waitClosed(t, s); msg != "" {
		t.Fatal(msg)
	}
	if during != 402 || calls.Load() != 1 {
		t.Fatal("stream header treated as a recovery")
	}
	clock.now = clock.now.Add(3 * time.Second)
	if bufferedStatus(t) != 200 || calls.Load() != 2 {
		t.Fatal("completed newer stream did not restore credential")
	}
}
