// Package memory implements long-term user memory for the Gaia agent.
//
// Memory is stored as a JSON file containing:
//   - User context (work, personal, current focus)
//   - History (recent months, earlier context, long-term background)
//   - Facts (extracted key-value pairs with categories and confidence)
//
// After each agent run, the memory middleware queues the conversation for
// asynchronous LLM-based memory update.  The dynamic context middleware
// injects the current memory into the system prompt on subsequent turns.
//
// This is a Go port of memory system.
package memory

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ---------------------------------------------------------------------------
// Data model
// ---------------------------------------------------------------------------

// Data is the top-level memory structure.
type Data struct {
	Version     string       `json:"version"`
	LastUpdated string       `json:"lastUpdated"`
	User        UserContext  `json:"user"`
	History     HistContext  `json:"history"`
	Facts       []Fact       `json:"facts"`
}

// UserContext holds user-specific context sections.
type UserContext struct {
	WorkContext     ContextSection `json:"workContext"`
	PersonalContext ContextSection `json:"personalContext"`
	TopOfMind       ContextSection `json:"topOfMind"`
}

// HistContext holds temporal context sections.
type HistContext struct {
	RecentMonths      ContextSection `json:"recentMonths"`
	EarlierContext    ContextSection `json:"earlierContext"`
	LongTermBackground ContextSection `json:"longTermBackground"`
}

// ContextSection is a summary with a timestamp.
type ContextSection struct {
	Summary   string `json:"summary"`
	UpdatedAt string `json:"updatedAt"`
}

// Fact is a single extracted fact about the user.
type Fact struct {
	ID          string  `json:"id"`
	Content     string  `json:"content"`
	Category    string  `json:"category"`
	Confidence  float64 `json:"confidence"`
	CreatedAt   string  `json:"createdAt"`
	Source      string  `json:"source"`
	SourceError string  `json:"sourceError,omitempty"`
}

// Empty returns an empty memory structure.
func Empty() Data {
	return Data{
		Version:     "1.0",
		LastUpdated: nowISO(),
		User: UserContext{
			WorkContext:     ContextSection{},
			PersonalContext: ContextSection{},
			TopOfMind:       ContextSection{},
		},
		History: HistContext{
			RecentMonths:       ContextSection{},
			EarlierContext:     ContextSection{},
			LongTermBackground: ContextSection{},
		},
		Facts: []Fact{},
	}
}

// ---------------------------------------------------------------------------
// Storage
// ---------------------------------------------------------------------------

// Storage persists memory data to a JSON file.
type Storage struct {
	mu   sync.RWMutex
	path string
	cache map[string]Data // keyed by userID
}

// NewStorage creates a new file-based memory storage.
func NewStorage(path string) *Storage {
	return &Storage{
		path:  path,
		cache: make(map[string]Data),
	}
}

// Load reads memory data for the given user.
func (s *Storage) Load(userID string) Data {
	s.mu.RLock()
	if d, ok := s.cache[userID]; ok {
		s.mu.RUnlock()
		return d
	}
	s.mu.RUnlock()

	// Load from file.
	d := s.loadFromFile(userID)

	s.mu.Lock()
	s.cache[userID] = d
	s.mu.Unlock()

	return d
}

// Save persists memory data for the given user.
func (s *Storage) Save(userID string, d Data) error {
	d.LastUpdated = nowISO()

	s.mu.Lock()
	s.cache[userID] = d
	s.mu.Unlock()

	return s.saveToFile(userID, d)
}

// loadFromFile reads the JSON file for a user.
func (s *Storage) loadFromFile(userID string) Data {
	// For MVP, all users share a single file: <path>/memory.json
	// Per-user files would be <path>/<userID>/memory.json
	filePath := s.filePath(userID)

	data, err := readFile(filePath)
	if err != nil {
		return Empty()
	}

	var d Data
	if err := json.Unmarshal(data, &d); err != nil {
		return Empty()
	}
	return d
}

// saveToFile writes the JSON file for a user.
func (s *Storage) saveToFile(userID string, d Data) error {
	filePath := s.filePath(userID)

	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal memory: %w", err)
	}

	return writeFile(filePath, data)
}

func (s *Storage) filePath(userID string) string {
	if userID == "" || userID == "default" {
		return s.path + "/memory.json"
	}
	return s.path + "/" + userID + "/memory.json"
}

// ---------------------------------------------------------------------------
// CRUD operations
// ---------------------------------------------------------------------------

// CreateFact adds a new fact to the user's memory.
func (s *Storage) CreateFact(userID, content, category string, confidence float64) (Data, error) {
	if strings.TrimSpace(content) == "" {
		return Data{}, fmt.Errorf("content cannot be empty")
	}
	if confidence < 0 || confidence > 1 || math.IsNaN(confidence) || math.IsInf(confidence, 0) {
		return Data{}, fmt.Errorf("confidence must be between 0 and 1")
	}

	d := s.Load(userID)
	cat := strings.TrimSpace(category)
	if cat == "" {
		cat = "context"
	}

	d.Facts = append(d.Facts, Fact{
		ID:         "fact_" + uuid.New().String()[:8],
		Content:    strings.TrimSpace(content),
		Category:   cat,
		Confidence: confidence,
		CreatedAt:  nowISO(),
		Source:     "manual",
	})

	if err := s.Save(userID, d); err != nil {
		return Data{}, fmt.Errorf("save: %w", err)
	}
	return d, nil
}

// DeleteFact removes a fact by ID.
func (s *Storage) DeleteFact(userID, factID string) (Data, error) {
	d := s.Load(userID)
	found := false
	filtered := make([]Fact, 0, len(d.Facts))
	for _, f := range d.Facts {
		if f.ID == factID {
			found = true
			continue
		}
		filtered = append(filtered, f)
	}
	if !found {
		return Data{}, fmt.Errorf("fact %q not found", factID)
	}

	d.Facts = filtered
	if err := s.Save(userID, d); err != nil {
		return Data{}, fmt.Errorf("save: %w", err)
	}
	return d, nil
}

// UpdateFact modifies an existing fact.
func (s *Storage) UpdateFact(userID, factID string, content, category *string, confidence *float64) (Data, error) {
	d := s.Load(userID)
	found := false

	for i, f := range d.Facts {
		if f.ID == factID {
			found = true
			if content != nil {
				if strings.TrimSpace(*content) == "" {
					return Data{}, fmt.Errorf("content cannot be empty")
				}
				d.Facts[i].Content = strings.TrimSpace(*content)
			}
			if category != nil {
				cat := strings.TrimSpace(*category)
				if cat == "" {
					cat = "context"
				}
				d.Facts[i].Category = cat
			}
			if confidence != nil {
				if *confidence < 0 || *confidence > 1 {
					return Data{}, fmt.Errorf("confidence must be between 0 and 1")
				}
				d.Facts[i].Confidence = *confidence
			}
			break
		}
	}
	if !found {
		return Data{}, fmt.Errorf("fact %q not found", factID)
	}

	if err := s.Save(userID, d); err != nil {
		return Data{}, fmt.Errorf("save: %w", err)
	}
	return d, nil
}

// Clear resets all memory for the user.
func (s *Storage) Clear(userID string) (Data, error) {
	d := Empty()
	if err := s.Save(userID, d); err != nil {
		return Data{}, fmt.Errorf("save: %w", err)
	}
	return d, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func nowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}
