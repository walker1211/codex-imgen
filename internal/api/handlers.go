package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func writeServiceError(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "internal_error"
	switch {
	case errors.Is(err, ErrReferenceCapacity):
		status, code = http.StatusTooManyRequests, "reference_capacity"
	case errors.Is(err, ErrJobFinished):
		status, code = http.StatusConflict, "job_finished"
	case errors.Is(err, ErrNotFound), err.Error() == ErrNotFound.Error():
		status, code = http.StatusNotFound, "not_found"
	case err.Error() == "prompt is required", strings.HasPrefix(err.Error(), "image path not found"), strings.HasPrefix(err.Error(), "image path must "):
		status, code = http.StatusBadRequest, "invalid_argument"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Envelope{Error: &APIError{Code: code, Message: serviceErrorMessage(code)}})
}

func handleCreateJob(w http.ResponseWriter, r *http.Request, service Service) {
	var req CreateJobRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(Envelope{OK: false, Error: &APIError{Code: "invalid_argument", Message: requestDecodeMessage(err)}})
		return
	}
	result, err := service.CreateJob(req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Envelope{OK: true, Data: result})
}

func handleListJobs(w http.ResponseWriter, r *http.Request, service Service) {
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	result, err := service.ListJobs(limit)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Envelope{OK: true, Data: result})
}

func handleJobByID(w http.ResponseWriter, r *http.Request, service Service) {
	jobID := jobIDFromPath(r.URL.Path)
	if strings.HasSuffix(r.URL.Path, "/cancel") {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := service.CancelJob(jobID); err != nil {
			writeServiceError(w, err)
			return
		}
		_ = json.NewEncoder(w).Encode(Envelope{OK: true, Data: map[string]string{"job_id": jobID, "status": "cancelled"}})
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	result, err := service.GetJob(jobID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Envelope{OK: true, Data: result})
}
