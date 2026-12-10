package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/design"
)

// MaxDesignNameLength is the maximum number of Unicode code points in a trimmed name.
const MaxDesignNameLength = 100

const (
	MaxDesignPlacements = 256
	MaxLightIDBytes     = 128
	// coordinateScale rounds saved coordinates to four decimal places.
	coordinateScale    = 1e4
	designQueryTimeout = 3 * time.Second
)

// Placement describes a light segment on the full photo, in fractions of its width and height.
// LightID is the ID of a light in the built-in catalog.
type Placement struct {
	LightID string  `json:"light_id"`
	X1      float64 `json:"x1"`
	Y1      float64 `json:"y1"`
	X2      float64 `json:"x2"`
	Y2      float64 `json:"y2"`
}

// Design is the metadata for an owned photo design.
type Design struct {
	ID      uuid.UUID
	UserID  uuid.UUID
	PhotoID uuid.UUID
	Name    string
}

func designFromDB(row db.Design) Design {
	return Design{ID: row.ID, UserID: row.UserID, PhotoID: row.PhotoID, Name: row.Name}
}

// DesignDraft is a full layout with an optional calibration change.
// ReplaceReference with a nil Reference explicitly clears calibration.
type DesignDraft struct {
	Layout           []Placement
	ReplaceReference bool
	Reference        *design.Reference
}

// EditorDesign holds the saved layout, calibration and ordered estimates.
type EditorDesign struct {
	Design
	Layout    []Placement
	Reference *design.Reference
	Estimates []design.Measurement
	Shopping  ShoppingSummary
}

// DesignQuerier is the database API required by DesignService.
type DesignQuerier interface {
	CreateDesign(context.Context, db.CreateDesignParams) (db.Design, error)
	GetDesignForUser(context.Context, db.GetDesignForUserParams) (db.Design, error)
	GetPhotoForUser(context.Context, db.GetPhotoForUserParams) (db.Photo, error)
	ListDesignsByPhoto(context.Context, db.ListDesignsByPhotoParams) ([]db.Design, error)
	UpdateDesignPlacementsForUser(context.Context, db.UpdateDesignPlacementsForUserParams) (int64, error)
}

// DesignService manages the current user's designs.
type DesignService struct {
	queries DesignQuerier
}

func NewDesignService(queries DesignQuerier) *DesignService {
	return &DesignService{queries: queries}
}

func normalizeDesignName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > MaxDesignNameLength {
		return "", ErrDesignInvalid
	}
	return name, nil
}

// Create adds a design to an owned photo. Replaying a submission key with the
// same name returns the existing design, leaving its name and layout unchanged.
// Reusing a spent key with a different name returns ErrDesignSubmissionReused
// and creates nothing, so a stale form never silently opens the old design.
func (s *DesignService) Create(ctx context.Context, userID, photoID, submissionKey uuid.UUID, name string) (Design, error) {
	name, err := normalizeDesignName(name)
	if err != nil || submissionKey == uuid.Nil {
		return Design{}, ErrDesignInvalid
	}
	design, err := s.queries.CreateDesign(ctx, db.CreateDesignParams{
		UserID: userID, PhotoID: photoID, Name: name, SubmissionKey: submissionKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Design{}, ErrDesignNotFound
	}
	// A deletion racing the INSERT's photo SELECT can surface via a foreign key.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" &&
		(pgErr.ConstraintName == "designs_photo_owner_fkey" || pgErr.ConstraintName == "designs_user_id_fkey") {
		return Design{}, ErrDesignNotFound
	}
	if err != nil {
		return Design{}, fmt.Errorf("create design: %w", err)
	}
	if err := checkReplay(design, name); err != nil {
		return Design{}, err
	}
	return designFromDB(design), nil
}

// checkReplay accepts the row CreateDesign returned only when it carries the
// submitted name: a new insert always does, and so does a replay of the same form.
func checkReplay(design db.Design, name string) error {
	if design.Name != name {
		return ErrDesignSubmissionReused
	}
	return nil
}

// Get returns an owned design, or ErrDesignNotFound if it is missing or foreign.
func (s *DesignService) Get(ctx context.Context, userID, designID uuid.UUID) (EditorDesign, error) {
	row, err := s.queries.GetDesignForUser(ctx, db.GetDesignForUserParams{ID: designID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return EditorDesign{}, ErrDesignNotFound
	}
	if err != nil {
		return EditorDesign{}, fmt.Errorf("get design: %w", err)
	}
	var layout []Placement
	if err := json.Unmarshal(row.Placements, &layout); err != nil {
		return EditorDesign{}, fmt.Errorf("decode stored placements: %w", err)
	}
	ref := referenceFromDB(row)
	estimates, err := measureLayout(ref, layout)
	if err != nil {
		// A corrupt stored reference is a server failure, not a bad GET request.
		return EditorDesign{}, fmt.Errorf("measure stored design: %v", err)
	}
	return EditorDesign{
		Design: designFromDB(row), Layout: layout, Reference: ref, Estimates: estimates,
		Shopping: NewShoppingSummary(ref, layout, estimates),
	}, nil
}

func referenceFromDB(row db.Design) *design.Reference {
	if !row.RefUnit.Valid {
		return nil // the database requires all fields to be present or all absent
	}
	return &design.Reference{
		Segment: design.Segment{X1: row.RefX1.Float64, Y1: row.RefY1.Float64, X2: row.RefX2.Float64, Y2: row.RefY2.Float64},
		Length:  row.RefLength.Float64, Unit: row.RefUnit.String, PhotoW: int(row.PhotoW.Int32), PhotoH: int(row.PhotoH.Int32),
	}
}

func measureLayout(ref *design.Reference, layout []Placement) ([]design.Measurement, error) {
	if ref == nil {
		return []design.Measurement{}, nil
	}
	results := make([]design.Measurement, 0, len(layout))
	for _, p := range layout {
		light, _ := catalog.Get(p.LightID)
		m, err := design.MeasureRun(ref, design.Segment{X1: p.X1, Y1: p.Y1, X2: p.X2, Y2: p.Y2}, light)
		if err != nil {
			return nil, err
		}
		results = append(results, *m)
	}
	return results, nil
}

// Preview measures a draft without writing it. An omitted reference uses the saved one.
func (s *DesignService) Preview(ctx context.Context, userID, designID uuid.UUID, draft DesignDraft) ([]design.Measurement, error) {
	_, _, estimates, err := s.measureDraft(ctx, userID, designID, draft)
	return estimates, err
}

// PreviewShopping returns the shopping list for a draft without writing it, from
// the same measurement as Preview. It is the second producer of the list, with Get.
func (s *DesignService) PreviewShopping(ctx context.Context, userID, designID uuid.UUID, draft DesignDraft) (ShoppingSummary, error) {
	ref, layout, estimates, err := s.measureDraft(ctx, userID, designID, draft)
	if err != nil {
		return ShoppingSummary{}, err
	}
	return NewShoppingSummary(ref, layout, estimates), nil
}

// measureDraft validates a draft and measures it against its effective reference.
func (s *DesignService) measureDraft(ctx context.Context, userID, designID uuid.UUID, draft DesignDraft) (*design.Reference, []Placement, []design.Measurement, error) {
	ctx, cancel := context.WithTimeout(ctx, designQueryTimeout)
	defer cancel()
	row, err := s.queries.GetDesignForUser(ctx, db.GetDesignForUserParams{ID: designID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, ErrDesignNotFound
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get design for preview: %w", err)
	}
	if err := validatePlacements(draft.Layout); err != nil {
		return nil, nil, nil, err
	}
	ref := referenceFromDB(row)
	if draft.ReplaceReference {
		ref = draft.Reference
	}
	if err := design.ValidateReference(ref); err != nil {
		return nil, nil, nil, err
	}
	layout := normalizePlacements(draft.Layout)
	estimates, err := measureLayout(ref, layout)
	if err != nil {
		return nil, nil, nil, err
	}
	return ref, layout, estimates, nil
}

// SavePlacements replaces the complete layout and optionally calibration in one update.
func (s *DesignService) SavePlacements(ctx context.Context, userID, designID uuid.UUID, draft DesignDraft) error {
	if err := validatePlacements(draft.Layout); err != nil {
		return err
	}
	params := db.UpdateDesignPlacementsForUserParams{ID: designID, UserID: userID, ReplaceReference: draft.ReplaceReference}
	if ref := draft.Reference; draft.ReplaceReference && ref != nil {
		if err := design.ValidateReference(ref); err != nil {
			return err
		}
		params.RefX1 = pgtype.Float8{Float64: ref.X1, Valid: true}
		params.RefY1 = pgtype.Float8{Float64: ref.Y1, Valid: true}
		params.RefX2 = pgtype.Float8{Float64: ref.X2, Valid: true}
		params.RefY2 = pgtype.Float8{Float64: ref.Y2, Valid: true}
		params.RefLength = pgtype.Float8{Float64: ref.Length, Valid: true}
		params.RefUnit = pgtype.Text{String: ref.Unit, Valid: true}
		params.PhotoW = pgtype.Int4{Int32: int32(ref.PhotoW), Valid: true}
		params.PhotoH = pgtype.Int4{Int32: int32(ref.PhotoH), Valid: true}
	}
	encoded, err := json.Marshal(normalizePlacements(draft.Layout))
	if err != nil {
		return fmt.Errorf("encode placements: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, designQueryTimeout)
	defer cancel()
	params.Placements = encoded
	rows, err := s.queries.UpdateDesignPlacementsForUser(ctx, params)
	if err != nil {
		return fmt.Errorf("update design placements: %w", err)
	}
	if rows == 0 {
		return ErrDesignNotFound
	}
	return nil
}

// normalizePlacements returns a copy of layout with every coordinate rounded to
// four decimal places and negative zero stored as 0. Order is untouched.
// It expects a layout that passed validatePlacements.
func normalizePlacements(layout []Placement) []Placement {
	out := make([]Placement, len(layout))
	for i, p := range layout {
		out[i] = Placement{
			LightID: p.LightID,
			X1:      roundCoordinate(p.X1), Y1: roundCoordinate(p.Y1),
			X2: roundCoordinate(p.X2), Y2: roundCoordinate(p.Y2),
		}
	}
	return out
}

func roundCoordinate(v float64) float64 {
	v = math.Round(v*coordinateScale) / coordinateScale
	if v == 0 {
		return 0 // folds -0 into +0
	}
	return v
}

func validatePlacements(layout []Placement) error {
	if layout == nil {
		return fmt.Errorf("%w: placements must be an array", ErrDesignPlacementsInvalid)
	}
	if len(layout) > MaxDesignPlacements {
		return fmt.Errorf("%w: at most %d placements are allowed", ErrDesignPlacementsInvalid, MaxDesignPlacements)
	}
	for i, p := range layout {
		if strings.TrimSpace(p.LightID) == "" || len(p.LightID) > MaxLightIDBytes || !utf8.ValidString(p.LightID) || strings.ContainsRune(p.LightID, 0) {
			return fmt.Errorf("%w: placement %d light_id must be nonblank UTF-8, at most %d bytes, and contain no NUL", ErrDesignPlacementsInvalid, i+1, MaxLightIDBytes)
		}
		if _, ok := catalog.Get(p.LightID); !ok {
			return fmt.Errorf("%w: placement %d light_id %q is not in the light catalog", ErrDesignPlacementsInvalid, i+1, p.LightID)
		}
		for _, coord := range [...]float64{p.X1, p.Y1, p.X2, p.Y2} {
			if math.IsNaN(coord) || coord < 0 || coord > 1 {
				return fmt.Errorf("%w: placement %d coordinates must be between 0 and 1", ErrDesignPlacementsInvalid, i+1)
			}
		}
	}
	return nil
}

// List returns the user's designs for a photo. An owned photo may have no designs.
func (s *DesignService) List(ctx context.Context, userID, photoID uuid.UUID) ([]Design, error) {
	_, err := s.queries.GetPhotoForUser(ctx, db.GetPhotoForUserParams{ID: photoID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDesignNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get design photo: %w", err)
	}
	designs, err := s.queries.ListDesignsByPhoto(ctx, db.ListDesignsByPhotoParams{UserID: userID, PhotoID: photoID})
	if err != nil {
		return nil, fmt.Errorf("list designs: %w", err)
	}
	result := make([]Design, len(designs))
	for i, design := range designs {
		result[i] = designFromDB(design)
	}
	return result, nil
}
