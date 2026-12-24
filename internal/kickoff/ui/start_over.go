package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// maxUpload is how large a picked zip may be, in bytes: what it may hold
// unpacked. A variable so tests can lower it.
var maxUpload = kickoff.MaxZipBytes()

// startedOver tells the page that the prototype was replaced: what the user
// typed about the old ones is forgotten.
func (s *session) startedOver() {
	s.startingOver = false
	s.show(func(v *view) {
		v.PrototypeSet++
		clear(s.works) // those runs were about the old ones
	})
}

// prototypeZip asks for a zip with the user's own mockups; an empty path stops.
func (s *session) prototypeZip(ctx context.Context) (kickoff.MockupsSource, error) {
	v, err := s.phaseView(kickoff.PhasePrototype, statusWaiting)
	if err != nil {
		return kickoff.MockupsSource{}, err
	}
	if v.Replaces, err = kickoff.HasPrototype(s.layout); err != nil {
		return kickoff.MockupsSource{}, err
	}
	v.AskZip, v.MaxZip, v.StartOver, v.Notes = true, maxUpload, s.startingOver, s.saidSoFar()
	answer, err := s.ask(ctx, v, func(_ *view, r request) error {
		if r.Answer == answerZip && r.upload != "" {
			s.uploads = append(s.uploads, r.upload)
			return nil
		}
		return only(answerStop)(nil, r)
	})
	if err != nil {
		return kickoff.MockupsSource{}, err
	}
	if answer.Answer == answerStop {
		s.stopped = true
		return kickoff.MockupsSource{}, nil
	}
	return kickoff.MockupsSource{Path: answer.upload, Name: "the file you picked", Done: func() { s.removeUpload(answer.upload) }}, nil
}

// removeUpload removes one picked zip, never another that is still in use.
// When it can't, it says so and keeps the zip in the list: the end of the run
// tries again, and then the next start.
func (s *session) removeUpload(path string) error {
	err := kickoff.RemoveMockupsUpload(path)
	if err != nil {
		fmt.Fprintf(s.out, "Warning: %v.\n", err)
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uploads = slices.DeleteFunc(s.uploads, func(p string) bool { return p == path })
	return nil
}

// dropUpload removes a zip that did not become an answer. It returns message,
// with why the zip is still there if it can't be removed.
func (s *session) dropUpload(path, message string) string {
	if path == "" {
		return message
	}
	s.mu.Lock()
	s.uploads = append(s.uploads, path)
	s.mu.Unlock()
	if err := s.removeUpload(path); err != nil {
		message += fmt.Sprintf(" (and kickoff could not %v; it tries again when it ends)", err)
	}
	return message
}

// takesUpload reports whether question number ask is open and takes a zip.
func (s *session) takesUpload(ask int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending != nil && s.view.Ask == ask && s.view.AskZip
}

// postMockups takes the zip the user picked as the answer to question ?ask.
// The request's body is the file. Its name is not sent.
func (s *server) postMockups(w http.ResponseWriter, r *http.Request) {
	s.uploads.RLock() // close waits for it
	defer s.uploads.RUnlock()
	if s.closed {
		fail(w, http.StatusServiceUnavailable, "kickoff is stopping")
		return
	}
	ask, err := strconv.Atoi(r.URL.Query().Get("ask"))
	if err != nil {
		fail(w, http.StatusBadRequest, "ask is not a number")
		return
	}
	if !s.session.takesUpload(ask) { // checked before a large file is read
		fail(w, http.StatusConflict, errStale.Error())
		return
	}
	tooLarge := fmt.Sprintf("this file is too large: a zip can be at most %d MB. Pick another one", maxUpload>>20)
	if r.ContentLength > maxUpload {
		fail(w, http.StatusRequestEntityTooLarge, tooLarge)
		return
	}
	path, err := kickoff.SaveMockupsUpload(s.session.layout, http.MaxBytesReader(w, r.Body, maxUpload))
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		fail(w, http.StatusRequestEntityTooLarge, s.session.dropUpload(path, tooLarge))
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, s.session.dropUpload(path, "the file could not be saved: "+err.Error()))
		return
	}
	if err := s.session.submit(request{Ask: ask, Answer: answerZip, upload: path}); err != nil {
		fail(w, http.StatusConflict, s.session.dropUpload(path, err.Error()))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// closeUploads waits for the uploads that are on their way and removes a zip
// nobody used, e.g. after Ctrl+C.
func (s *server) closeUploads() {
	s.uploads.Lock()
	s.closed = true
	s.uploads.Unlock()
	s.session.mu.Lock()
	left := slices.Clone(s.session.uploads)
	s.session.mu.Unlock()
	for _, path := range left {
		s.session.removeUpload(path)
	}
}
