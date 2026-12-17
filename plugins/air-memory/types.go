package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

var kinds = []string{"profile", "preference", "rule", "reference", "fact", "procedure", "episode"}
var errDenied = errors.New("access denied")
var errInvalid = errors.New("invalid input")

// Actor is bound by the transport. Tool arguments can only narrow it.
type Actor struct {
	Agent   string `json:"agent"`
	Project string `json:"project"`
}
type Input struct {
	ID      string   `json:"id,omitempty"`
	Text    string   `json:"text"`
	Kind    string   `json:"kind"`
	Scope   string   `json:"scope"`
	Project string   `json:"project,omitempty"`
	Tags    []string `json:"tags"`
	Why     string   `json:"why,omitempty"`
}
type Query struct {
	Query   string   `json:"query"`
	Kind    string   `json:"kind"`
	Scope   string   `json:"scope"`
	Project string   `json:"project"`
	Tags    []string `json:"tags"`
	Limit   int      `json:"limit"`
}
type Memory struct {
	Input
	Owner       string   `json:"owner"`
	Key         string   `json:"key,omitempty"`
	Entities    []string `json:"entities"`
	Topic       string   `json:"topic,omitempty"`
	Updated     int64    `json:"updated"` // UTC milliseconds
	Version     int64    `json:"version"`
	Archived    string   `json:"archived,omitempty"`
	Strength    int      `json:"strength"`
	Source      string   `json:"source"`
	Observation int64    `json:"observation,omitempty"` // durable delivery order, independent of retries
}
type Config struct {
	Extract      bool   `json:"extract"`
	Dream        bool   `json:"dream"`
	ExtractModel string `json:"extractModel"`
	DreamModel   string `json:"dreamModel"`
	Hourly       int    `json:"hourly"`
	Daily        int    `json:"daily"`
	IdleMinutes  int    `json:"idleMinutes"`
}
type Event struct {
	TopicID      string          `json:"topicId"`
	AgentID      string          `json:"agentId"`
	ProjectPaths []string        `json:"projectPaths"`
	UserMessage  string          `json:"userMessage"`
	TurnMessages json.RawMessage `json:"turnMessages"`
	ToolSummary  json.RawMessage `json:"toolSummary"`
	Reason       string          `json:"reason"`
}
type Fact struct {
	Text     string   `json:"text"`
	Kind     string   `json:"kind"`
	Key      string   `json:"key"` // stable single-valued attribute for corrections
	Tags     []string `json:"tags"`
	Entities []string `json:"entities"`
	Why      string   `json:"why"`
}
type Analysis struct {
	Summary string `json:"summary"`
	Facts   []Fact `json:"facts"`
}
type Proposal struct {
	Older  string `json:"older"`
	Newer  string `json:"newer"`
	Reason string `json:"reason"` // duplicate or superseded
}

type Store struct {
	db         *sql.DB
	dir        string
	airPath    string
	model      atomic.Pointer[Model]
	providerMu sync.Mutex
	slots      chan struct{}
	wake       chan struct{}
	now        func() time.Time
}

type Tools interface {
	Search(context.Context, Actor, Query) ([]Memory, error)
	Save(context.Context, Actor, Input) (Memory, error)
	Forget(context.Context, Actor, string) error
	Identity(context.Context, Actor, string) (Actor, error)
}
