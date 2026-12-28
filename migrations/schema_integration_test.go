//go:build integration

package migrations

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

const (
	userID      = "00000000-0000-0000-0000-000000000001"
	challengeID = "00000000-0000-0000-0000-0000000000c1"
	categoryID  = "00000000-0000-0000-0000-0000000000ca"
	// Another category of the fixture challenge, another user and another challenge.
	timeCategoryID   = "00000000-0000-0000-0000-0000000000cb"
	otherUserID      = "00000000-0000-0000-0000-000000000002"
	otherChallengeID = "00000000-0000-0000-0000-0000000000c2"
	deadID           = "00000000-0000-0000-0000-00000000dead"
	// Two invitations of the fixture challenge.
	invitationID      = "00000000-0000-0000-0000-0000000000a1"
	otherInvitationID = "00000000-0000-0000-0000-0000000000a2"
	// Two activities, of the fixture user for the first.
	activityID      = "00000000-0000-0000-0000-0000000000ac"
	otherActivityID = "00000000-0000-0000-0000-0000000000ad"
	// A WOD of the fixture challenge.
	wodID = "00000000-0000-0000-0000-0000000000d1"
)

// fixture is a user and a two-week challenge the cases build on.
const fixture = `
INSERT INTO users (id, auth_subject) VALUES ('` + userID + `', 'schema|1');
INSERT INTO challenges (id, title, visibility, timezone, starts_at, ends_at, created_by)
VALUES ('` + challengeID + `', 'Spring', 'public', 'America/Montreal',
        '2026-12-01 05:00Z', '2026-12-15 05:00Z', '` + userID + `');`

// eliminationFixture is the elimination category of the fixture challenge
// and its only participant.
const eliminationFixture = `
INSERT INTO categories (id, challenge_id, type, position) VALUES ('` + categoryID + `', '` + challengeID + `', 'elimination', 3);
INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'active', '2026-12-02Z', NULL);`

// otherChallengeFixture is a second challenge of the same creator.
const otherChallengeFixture = `
INSERT INTO challenges (id, title, visibility, timezone, starts_at, ends_at, created_by)
VALUES ('` + otherChallengeID + `', 'Autumn', 'public', 'UTC', '2026-12-01Z', '2026-12-15Z', '` + userID + `');`

// exerciseRow is the insertion of an exercise created by a user.
func exerciseRow(user, name, unit string) string {
	return `INSERT INTO creator_exercises (user_id, name, unit) VALUES ('` + user + `', ` + name + `, '` + unit + `');`
}

// snapshotRow is the insertion of the snapshot of a category.
func snapshotRow(category, challenge, categoryType string) string {
	return `INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) VALUES ('` + category + `', '` + challenge + `', '` + categoryType + `', '{"entries": []}', '2026-12-15Z');`
}

// adminActionRow is the insertion of an admin action of the fixture user on
// the fixture challenge, with SQL expressions for its action, target type,
// challenges, values (old and new alike) and reason.
func adminActionRow(action, targetType, challenges, value, reason string) string {
	return `INSERT INTO admin_actions (admin_id, created_at, action, target_type, target_id, challenge_ids, old_value, new_value, reason) VALUES ('` + userID + `', '2026-12-02Z', ` + action + `, ` + targetType + `, '` + challengeID + `', ` + challenges + `, ` + value + `, ` + value + `, ` + reason + `);`
}

// invitationRow is the insertion of invitation id of the fixture challenge,
// created at its start, with SQL expressions for its token hash, its expiry
// and its revocation.
func invitationRow(id, tokenHash, expiresAt, revokedAt string) string {
	return `INSERT INTO invitations (id, challenge_id, invited_by, token_hash, expires_at, created_at, revoked_at) VALUES ('` + id + `', '` + challengeID + `', '` + userID + `', ` + tokenHash + `, ` + expiresAt + `, '2026-12-01Z', ` + revokedAt + `);`
}

// recipientRow is the link of user to the invitation of invitationRow.
func recipientRow(user string) string {
	return `INSERT INTO invitation_recipients VALUES ('` + invitationID + `', '` + user + `', '2026-12-02Z');`
}

// wodRow is the insertion of a For Time of the fixture challenge, with SQL
// expressions for its id, challenge, day, title and author.
func wodRow(id, challenge, day, title, author string) string {
	return `INSERT INTO wods (id, challenge_id, day, title, created_by, format, parts) VALUES (` + id + `, '` + challenge + `', '` + day + `', ` + title + `, '` + author + `', 'for_time', '[]');`
}

// wod is the For Time wodID of the fixture challenge, on its first day.
const wod = `INSERT INTO wods (id, challenge_id, day, created_by, format, parts) VALUES ('` + wodID + `', '` + challengeID + `', '2026-12-01', '` + userID + `', 'for_time', '[]');`

// oldWODRow is wodRow on a schema before the parts (000057).
func oldWODRow(id, challenge, day, title, author string) string {
	return `INSERT INTO wods (id, challenge_id, day, title, created_by, format) VALUES (` + id + `, '` + challenge + `', '` + day + `', ` + title + `, '` + author + `', 'for_time');`
}

// oldWOD is wod on a schema before the parts (000057).
const oldWOD = `INSERT INTO wods (id, challenge_id, day, created_by, format) VALUES ('` + wodID + `', '` + challengeID + `', '2026-12-01', '` + userID + `', 'for_time');`

// partRow is the insertion of a part of the WOD wodID, with SQL expressions
// for its position and description.
func partRow(position, description string) string {
	return `INSERT INTO wod_parts (wod_id, position, description) VALUES ('` + wodID + `', ` + position + `, ` + description + `);`
}

// labeledPart is the insertion of a part of the WOD wodID, with SQL
// expressions for its position, name, kind and coach note.
func labeledPart(position, name, kind, coachNote string) string {
	return `INSERT INTO wod_parts (wod_id, position, description, name, kind, coach_note) VALUES ('` + wodID + `', ` + position + `, 'Squats', ` + name + `, ` + kind + `, ` + coachNote + `);`
}

// modeRow is the insertion of part 1 of the WOD wodID, with SQL expressions
// for its score type, fixed duration, reps counted, time cap and reps to do.
func modeRow(scoreType, fixedDuration, repsCounted, timeCap, targetReps string) string {
	return `INSERT INTO wod_parts (wod_id, position, description, score_type, fixed_duration_seconds, reps_counted, time_cap_seconds, target_reps) VALUES ('` + wodID + `', 1, 'Squats', ` + scoreType + `, ` + fixedDuration + `, ` + repsCounted + `, ` + timeCap + `, ` + targetReps + `);`
}

// resultFixture is the WOD wodID and the activity of activityFixture.
const resultFixture = wod + activityFixture

// activityFixture is the crossfit activity activityID of the fixture user.
const activityFixture = `
INSERT INTO activities (id, user_id, sport_code, started_at, duration_seconds) VALUES ('` + activityID + `', '` + userID + `', 'crossfit', '2026-12-02Z', 3600);`

// resultRow is the insertion of a result of the user for the WOD on the
// activity, with an SQL expression for its time.
func resultRow(activity, user, wod, timeSeconds string) string {
	return `INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) VALUES ('` + activity + `', '` + user + `', '` + wod + `', ` + timeSeconds + `, true);`
}

// countedRow is a result of rounds and reps, without a time, with SQL
// expressions for both.
func countedRow(activity, user, wod, rounds, reps string) string {
	return `INSERT INTO wod_results (activity_id, user_id, wod_id, rounds, reps, rx) VALUES ('` + activity + `', '` + user + `', '` + wod + `', ` + rounds + `, ` + reps + `, true);`
}

// maxRow is the result of a Max, with SQL expressions for its value and rx.
func maxRow(value, rx string) string {
	return `INSERT INTO wod_results (activity_id, user_id, wod_id, max_value, rx) VALUES ('` + activityID + `', '` + userID + `', '` + wodID + `', ` + value + `, ` + rx + `);`
}

// setTimesRow is the result of a For Time with a regular start, with an SQL
// expression for the times of its sets.
func setTimesRow(setTimes string) string {
	return `INSERT INTO wod_results (activity_id, user_id, wod_id, set_times, rx) VALUES ('` + activityID + `', '` + userID + `', '` + wodID + `', ` + setTimes + `, true);`
}

// typed makes every WOD of the fixture one of a format, with SQL expressions
// for its format, variant, duration and time cap.
func typed(format, variant, duration, timeCap string) string {
	return `UPDATE wods SET format = ` + format + `, variant = ` + variant + `, duration_seconds = ` + duration + `, time_cap_seconds = ` + timeCap + `;`
}

// otherActivityFixture is a second crossfit activity of the fixture user.
const otherActivityFixture = `INSERT INTO activities (id, user_id, sport_code, started_at, duration_seconds) VALUES ('` + otherActivityID + `', '` + userID + `', 'crossfit', '2026-12-03Z', 3600);`

// TestConstraints runs each statement on the fixture, in a transaction rolled
// back afterwards, and checks the constraint that refuses it (none: accepted).
func TestConstraints(t *testing.T) {
	pool := testdb.New(t)
	tests := []struct {
		name       string
		sql        string
		constraint string
	}{
		// users division (000027)
		{name: "divisions", sql: `UPDATE users SET division = 'men' WHERE id = '` + userID + `'; UPDATE users SET division = 'women' WHERE id = '` + userID + `'`},
		{name: "other division", sql: `UPDATE users SET division = 'mixed' WHERE id = '` + userID + `'`, constraint: "users_division_check"},

		// users texts (000002, 000010)
		{name: "users texts at their bounds", sql: `UPDATE users SET language = 'fr', first_name = 'a', last_name = repeat('a', 50), email = 'a@b' WHERE id = '` + userID + `'`},
		{name: "users texts at their other bounds", sql: `UPDATE users SET language = 'en', first_name = repeat('a', 50), last_name = 'a', email = repeat('a', 254) WHERE id = '` + userID + `'`},
		{name: "unknown language", sql: `UPDATE users SET language = 'de' WHERE id = '` + userID + `'`, constraint: "users_language_check"},
		{name: "empty first name", sql: `UPDATE users SET first_name = '' WHERE id = '` + userID + `'`, constraint: "users_first_name_check"},
		{name: "first name of 51 characters", sql: `UPDATE users SET first_name = repeat('a', 51) WHERE id = '` + userID + `'`, constraint: "users_first_name_check"},
		{name: "empty last name", sql: `UPDATE users SET last_name = '' WHERE id = '` + userID + `'`, constraint: "users_last_name_check"},
		{name: "last name of 51 characters", sql: `UPDATE users SET last_name = repeat('a', 51) WHERE id = '` + userID + `'`, constraint: "users_last_name_check"},
		{name: "email of 2 characters", sql: `UPDATE users SET email = 'a@' WHERE id = '` + userID + `'`, constraint: "users_email_check"},
		{name: "email of 255 characters", sql: `UPDATE users SET email = repeat('a', 255) WHERE id = '` + userID + `'`, constraint: "users_email_check"},

		// participants division (000028)
		{name: "participation divisions", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'active', '2026-12-02Z', NULL, 'men'); UPDATE participants SET division = 'women'; UPDATE participants SET division = NULL`},
		{name: "other participation division", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'active', '2026-12-02Z', NULL, 'mixed')`, constraint: "participants_division_check"},

		// sports (000003, without the suggested factor since 000034)
		{name: "unknown distance mode", sql: `INSERT INTO sports (code, distance_mode) VALUES ('canoe', 'sometimes')`, constraint: "sports_distance_mode_check"},
		{name: "uppercase code", sql: `INSERT INTO sports (code, distance_mode) VALUES ('Canoe', 'required')`, constraint: "sports_code_check"},
		{name: "elevation gain for a sport without distance", sql: `INSERT INTO sports (code, distance_mode, elevation_allowed) VALUES ('dance', 'none', true)`, constraint: "sports_elevation_allowed_by_mode"},
		{name: "every distance mode", sql: `INSERT INTO sports (code, distance_mode) VALUES ('canoe', 'required'), ('kayak', 'optional'), ('dance', 'none')`},

		// sports.distance_factor (000062)
		{name: "distance factors", sql: `INSERT INTO sports (code, distance_mode, distance_factor) VALUES ('canoe', 'required', 0.3), ('kayak', 'required', 1)`},
		{name: "zero distance factor", sql: `INSERT INTO sports (code, distance_mode, distance_factor) VALUES ('canoe', 'required', 0)`, constraint: "sports_distance_factor_check"},
		{name: "negative distance factor", sql: `INSERT INTO sports (code, distance_mode, distance_factor) VALUES ('canoe', 'required', -0.3)`, constraint: "sports_distance_factor_check"},
		{name: "distance factor above 1", sql: `INSERT INTO sports (code, distance_mode, distance_factor) VALUES ('canoe', 'required', 1.5)`, constraint: "sports_distance_factor_check"},

		// sports.max_pace_seconds_per_km (000064)
		{name: "pace caps", sql: `INSERT INTO sports (code, distance_mode, max_pace_seconds_per_km) VALUES ('canoe', 'required', 900), ('kayak', 'required', NULL)`},
		{name: "zero pace cap", sql: `INSERT INTO sports (code, distance_mode, max_pace_seconds_per_km) VALUES ('canoe', 'required', 0)`, constraint: "sports_max_pace_check"},
		{name: "negative pace cap", sql: `INSERT INTO sports (code, distance_mode, max_pace_seconds_per_km) VALUES ('canoe', 'required', -900)`, constraint: "sports_max_pace_check"},

		// challenges (000004)
		{name: "valid challenge", sql: `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by) VALUES ('T', 'private', 'UTC', '2026-12-01Z', '2026-12-15Z', '` + userID + `')`},
		{name: "other visibility", sql: `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by) VALUES ('T', 'friends', 'UTC', '2026-12-01Z', '2026-12-15Z', '` + userID + `')`, constraint: "challenges_visibility_check"},
		{name: "end before start", sql: `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by) VALUES ('T', 'public', 'UTC', '2026-12-15Z', '2026-12-01Z', '` + userID + `')`, constraint: "challenges_window_check"},
		{name: "end at start", sql: `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by) VALUES ('T', 'public', 'UTC', '2026-12-01Z', '2026-12-01Z', '` + userID + `')`, constraint: "challenges_window_check"},
		{name: "unknown creator", sql: `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by) VALUES ('T', 'public', 'UTC', '2026-12-01Z', '2026-12-15Z', '00000000-0000-0000-0000-00000000dead')`, constraint: "challenges_created_by_fkey"},

		// challenges.reference_sport (000013)
		{name: "ride as the reference sport", sql: `INSERT INTO challenges (title, visibility, timezone, reference_sport, starts_at, ends_at, created_by) VALUES ('T', 'public', 'UTC', 'ride', '2026-12-01Z', '2026-12-15Z', '` + userID + `')`},
		{name: "unknown reference sport", sql: `INSERT INTO challenges (title, visibility, timezone, reference_sport, starts_at, ends_at, created_by) VALUES ('T', 'public', 'UTC', 'curling', '2026-12-01Z', '2026-12-15Z', '` + userID + `')`, constraint: "challenges_reference_sport_fkey"},

		// categories (000004)
		{name: "the 3 categories", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'cumulative_time', 1), ('` + challengeID + `', 'cumulative_distance', 2), ('` + challengeID + `', 'elimination', 3)`},
		{name: "unknown category type", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'fastest', 1)`, constraint: "categories_type_check"},
		{name: "position 0", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'cumulative_time', 0)`, constraint: "categories_position_check"},
		{name: "params not an object", sql: `INSERT INTO categories (challenge_id, type, position, params) VALUES ('` + challengeID + `', 'cumulative_time', 1, '[]')`, constraint: "categories_params_check"},
		{name: "same type twice", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'cumulative_time', 1), ('` + challengeID + `', 'cumulative_time', 2)`, constraint: "categories_challenge_type_key"},
		{name: "same position twice", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'cumulative_time', 1), ('` + challengeID + `', 'elimination', 1)`, constraint: "categories_challenge_position_key"},

		// categories and elimination renamed (000012)
		{name: "former run elimination type", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'run_elimination', 3)`, constraint: "categories_type_check"},
		{name: "former run elimination type recorded", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, category_type, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 'run_elimination', 2, 4000, 6000)`, constraint: "elimination_category_type_check"},

		// points category (000014)
		{name: "the 4 categories", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'cumulative_time', 1), ('` + challengeID + `', 'cumulative_distance', 2), ('` + challengeID + `', 'elimination', 3), ('` + challengeID + `', 'points', 4)`},

		// cumulative elevation category (000017)
		{name: "the 5 categories", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'cumulative_time', 1), ('` + challengeID + `', 'cumulative_distance', 2), ('` + challengeID + `', 'elimination', 3), ('` + challengeID + `', 'points', 4), ('` + challengeID + `', 'cumulative_elevation', 5)`},

		// crossfit category (000029, without Attendance since 000061) and wods
		{name: "the crossfit category", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'wod', 7)`},
		{name: "former attendance type", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'attendance', 6)`, constraint: "categories_type_check"},
		{name: "position 8", sql: `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'wod', 8)`, constraint: "categories_position_check"},
		{name: "wod with its bounds", sql: wodRow("DEFAULT", challengeID, "2026-12-01", "repeat('é', 80)", userID) + wodRow("DEFAULT", challengeID, "2026-12-02", "'A'", userID)},
		{name: "two wods the same day (000045)", sql: wod + wodRow("DEFAULT", challengeID, "2026-12-01", "NULL", userID)},
		{name: "wods the same day in two challenges", sql: otherChallengeFixture + wod + wodRow("DEFAULT", otherChallengeID, "2026-12-01", "NULL", userID)},
		{name: "empty wod title", sql: wodRow("DEFAULT", challengeID, "2026-12-01", "''", userID), constraint: "wods_title_check"},
		{name: "wod title of 81 characters", sql: wodRow("DEFAULT", challengeID, "2026-12-01", "repeat('a', 81)", userID), constraint: "wods_title_check"},
		{name: "wod of an unknown challenge", sql: wodRow("DEFAULT", deadID, "2026-12-01", "NULL", userID), constraint: "wods_challenge_id_fkey"},
		{name: "wod by an unknown author", sql: wodRow("DEFAULT", challengeID, "2026-12-01", "NULL", deadID), constraint: "wods_created_by_fkey"},

		// time caps (000038)
		{name: "wod time caps of 1 s and 4 h", sql: wod + wodRow("DEFAULT", challengeID, "2026-12-02", "NULL", userID) + `UPDATE wods SET format = 'for_time', time_cap_seconds = 1 WHERE id = '` + wodID + `'; UPDATE wods SET format = 'for_time', time_cap_seconds = 14400 WHERE id <> '` + wodID + `';`},
		{name: "wod time cap of 0", sql: wod + `UPDATE wods SET format = 'for_time', time_cap_seconds = 0;`, constraint: "wods_time_cap_seconds_check"},
		{name: "wod time cap over 4 h", sql: wod + `UPDATE wods SET format = 'for_time', time_cap_seconds = 14401;`, constraint: "wods_time_cap_seconds_check"},

		// typed WODs (000040)
		{name: "amraps of 1 min and 4 h", sql: wod + typed("'amrap'", "NULL", "60", "NULL") + wodRow("DEFAULT", challengeID, "2026-12-02", "NULL", userID) + `UPDATE wods SET format = 'amrap', duration_seconds = 14400 WHERE id <> '` + wodID + `';`},
		{name: "amrap of 12 min 30 s, to the second", sql: wod + typed("'amrap'", "NULL", "750", "NULL")},
		{name: "amrap of 59 s", sql: wod + typed("'amrap'", "NULL", "59", "NULL"), constraint: "wods_duration_seconds_check"},
		{name: "amrap over 4 h", sql: wod + typed("'amrap'", "NULL", "14401", "NULL"), constraint: "wods_duration_seconds_check"},
		{name: "amrap without a duration", sql: wod + typed("'amrap'", "NULL", "NULL", "NULL"), constraint: "wods_duration_by_format"},
		{name: "amrap with a variant", sql: wod + typed("'amrap'", "'total'", "600", "NULL"), constraint: "wods_variant_by_format"},
		{name: "amrap with a time cap", sql: wod + typed("'amrap'", "NULL", "600", "600"), constraint: "wods_time_cap_by_format"},
		{name: "for time with and without a time cap", sql: wod + typed("'for_time'", "NULL", "NULL", "1200") + wodRow("DEFAULT", challengeID, "2026-12-02", "NULL", userID) + `UPDATE wods SET format = 'for_time' WHERE id <> '` + wodID + `';`},
		{name: "for time with a variant", sql: wod + typed("'for_time'", "'total'", "NULL", "NULL"), constraint: "wods_variant_by_format"},
		{name: "for time with a duration", sql: wod + typed("'for_time'", "NULL", "600", "NULL"), constraint: "wods_duration_by_format"},
		{name: "emom death by of 4 h", sql: wod + typed("'emom'", "'death_by'", "14400", "NULL")},
		{name: "emom max reps of 1 min and cumulative time", sql: wod + typed("'emom'", "'max_reps'", "60", "NULL") + typed("'emom'", "'cumulative_time'", "720", "NULL")},
		{name: "emom of 241 min", sql: wod + typed("'emom'", "'max_reps'", "14460", "NULL"), constraint: "wods_duration_seconds_check"},
		{name: "emom with a time cap", sql: wod + typed("'emom'", "'max_reps'", "720", "600"), constraint: "wods_time_cap_by_format"},
		{name: "emom of 12 min 30 s", sql: wod + typed("'emom'", "'max_reps'", "750", "NULL"), constraint: "wods_duration_by_format"},
		{name: "emom without a duration", sql: wod + typed("'emom'", "'max_reps'", "NULL", "NULL"), constraint: "wods_duration_by_format"},
		{name: "emom without a variant", sql: wod + typed("'emom'", "NULL", "720", "NULL"), constraint: "wods_variant_by_format"},
		{name: "emom with a tabata variant", sql: wod + typed("'emom'", "'total'", "720", "NULL"), constraint: "wods_variant_by_format"},
		{name: "tabatas total and lowest interval", sql: wod + typed("'tabata'", "'total'", "NULL", "NULL") + typed("'tabata'", "'lowest_interval'", "NULL", "NULL")},
		{name: "tabata with an emom variant", sql: wod + typed("'tabata'", "'max_reps'", "NULL", "NULL"), constraint: "wods_variant_by_format"},
		{name: "emom of an unknown variant", sql: wod + typed("'emom'", "'ladder'", "720", "NULL"), constraint: "wods_variant_by_format"},
		{name: "tabata without a variant", sql: wod + typed("'tabata'", "NULL", "NULL", "NULL"), constraint: "wods_variant_by_format"},
		{name: "tabata with a time cap", sql: wod + typed("'tabata'", "'total'", "NULL", "600"), constraint: "wods_time_cap_by_format"},
		{name: "tabata with a duration", sql: wod + typed("'tabata'", "'total'", "240", "NULL"), constraint: "wods_duration_by_format"},
		{name: "unknown format", sql: wod + typed("'chipper'", "NULL", "NULL", "NULL"), constraint: "wods_format_check"},

		// max wods and their unit (000047)
		{name: "max in kg, lbs and cm", sql: wod + `UPDATE wods SET format = 'max', max_unit = 'kg'; UPDATE wods SET max_unit = 'lbs'; UPDATE wods SET max_unit = 'cm'`},
		{name: "max without a unit", sql: wod + `UPDATE wods SET format = 'max'`, constraint: "wods_max_unit_by_format"},
		{name: "unit of a for time", sql: wod + `UPDATE wods SET max_unit = 'kg'`, constraint: "wods_max_unit_by_format"},
		{name: "unknown max unit", sql: wod + `UPDATE wods SET format = 'max', max_unit = 'm'`, constraint: "wods_max_unit_check"},

		// time given of a max (000054)
		{name: "max with and without a time given", sql: wod + `UPDATE wods SET format = 'max', max_unit = 'kg', duration_seconds = 60; UPDATE wods SET duration_seconds = 14400; UPDATE wods SET duration_seconds = 601; UPDATE wods SET duration_seconds = NULL`},
		{name: "max with a time given of 59 s", sql: wod + `UPDATE wods SET format = 'max', max_unit = 'kg', duration_seconds = 59`, constraint: "wods_duration_seconds_check"},
		{name: "max with a time given over 4 h", sql: wod + `UPDATE wods SET format = 'max', max_unit = 'kg', duration_seconds = 14401`, constraint: "wods_duration_seconds_check"},

		// coach notes of the wods (000046, without the kind since 000053)
		{name: "wod coach notes at their bounds", sql: wod + `UPDATE wods SET coach_note = repeat('a', 500); UPDATE wods SET coach_note = 'a'; UPDATE wods SET coach_note = NULL`},
		{name: "empty wod coach note", sql: wod + `UPDATE wods SET coach_note = ''`, constraint: "wods_coach_note_check"},
		{name: "wod coach note of 501 characters", sql: wod + `UPDATE wods SET coach_note = repeat('a', 501)`, constraint: "wods_coach_note_check"},

		// exercises and start interval (000057), max in inches (000058)
		{name: "wod with parts", sql: wod + `UPDATE wods SET parts = '[{"exercises": [{"code": "thruster", "quantity": 21}]}]'; UPDATE wods SET parts = '[]'`},
		{name: "wod parts not an array", sql: wod + `UPDATE wods SET parts = '{"exercises": []}'`, constraint: "wods_parts_check"},
		{name: "wod parts of JSON null", sql: wod + `UPDATE wods SET parts = 'null'`, constraint: "wods_parts_check"},
		{name: "start intervals of 10 s and 1 h, for time and max", sql: wod + `UPDATE wods SET start_interval_seconds = 10; UPDATE wods SET start_interval_seconds = 3600; UPDATE wods SET format = 'max', max_unit = 'kg'`},
		{name: "start interval of a max with a time given", sql: wod + `UPDATE wods SET format = 'max', max_unit = 'kg', duration_seconds = 600, start_interval_seconds = 60`},
		{name: "start interval of 9 s", sql: wod + `UPDATE wods SET start_interval_seconds = 9`, constraint: "wods_start_interval_seconds_check"},
		{name: "start interval over 1 h", sql: wod + `UPDATE wods SET start_interval_seconds = 3601`, constraint: "wods_start_interval_seconds_check"},
		{name: "start interval with a time cap", sql: wod + typed("'for_time'", "NULL", "NULL", "1200") + `UPDATE wods SET start_interval_seconds = 60`, constraint: "wods_start_interval_by_format"},
		{name: "start interval of an amrap", sql: wod + typed("'amrap'", "NULL", "600", "NULL") + `UPDATE wods SET start_interval_seconds = 60`, constraint: "wods_start_interval_by_format"},
		{name: "start interval of an emom", sql: wod + typed("'emom'", "'max_reps'", "720", "NULL") + `UPDATE wods SET start_interval_seconds = 60`, constraint: "wods_start_interval_by_format"},
		{name: "start interval of a tabata", sql: wod + typed("'tabata'", "'total'", "NULL", "NULL") + `UPDATE wods SET start_interval_seconds = 60`, constraint: "wods_start_interval_by_format"},
		{name: "max in inches", sql: wod + `UPDATE wods SET format = 'max', max_unit = 'in'`},
		{name: "unit in inches of a for time", sql: wod + `UPDATE wods SET max_unit = 'in'`, constraint: "wods_max_unit_by_format"},

		// wod_results (000039), rounds and reps (000040)
		{name: "result of 4 h", sql: resultFixture + resultRow(activityID, userID, wodID, "14400")},
		{name: "0 rounds and 10000 reps", sql: resultFixture + countedRow(activityID, userID, wodID, "0", "10000")},
		{name: "10000 rounds and 0 reps", sql: resultFixture + countedRow(activityID, userID, wodID, "10000", "0")},
		{name: "result of 1 s", sql: resultFixture + resultRow(activityID, userID, wodID, "1")},
		{name: "result not finished: its reps", sql: resultFixture + countedRow(activityID, userID, wodID, "NULL", "42")},
		// the shape of a result (000044)
		{name: "result without any value", sql: resultFixture + resultRow(activityID, userID, wodID, "NULL"), constraint: "wod_results_values_check"},
		{name: "result of a time and reps", sql: resultFixture + resultRow(activityID, userID, wodID, "600") + `UPDATE wod_results SET reps = 10;`, constraint: "wod_results_values_check"},
		{name: "result of a time and rounds", sql: resultFixture + countedRow(activityID, userID, wodID, "3", "10") + `UPDATE wod_results SET time_seconds = 600;`, constraint: "wod_results_values_check"},
		{name: "result of rounds without reps", sql: resultFixture + countedRow(activityID, userID, wodID, "3", "NULL"), constraint: "wod_results_values_check"},
		// the result of a max (000049)
		{name: "max of 0.5 and 1000", sql: resultFixture + maxRow("0.5", "false") + `UPDATE wod_results SET max_value = 1000;`},
		{name: "max of 0", sql: resultFixture + maxRow("0", "false"), constraint: "wod_results_max_value_check"},
		{name: "max over 1000", sql: resultFixture + maxRow("1000.5", "false"), constraint: "wod_results_max_value_check"},
		{name: "max not by 0.5", sql: resultFixture + maxRow("2.3", "false"), constraint: "wod_results_max_value_check"},
		{name: "max with rx", sql: resultFixture + maxRow("100", "true"), constraint: "wod_results_values_check"},
		{name: "max and reps", sql: resultFixture + maxRow("100", "false") + `UPDATE wod_results SET reps = 10;`, constraint: "wod_results_values_check"},
		{name: "time and max", sql: resultFixture + resultRow(activityID, userID, wodID, "600") + `UPDATE wod_results SET max_value = 100;`, constraint: "wod_results_values_check"},
		// the times of the sets (000059)
		{name: "set times at their bounds, sets not finished", sql: resultFixture + setTimesRow("'{1,3600,NULL}'") + `UPDATE wod_results SET set_times = '{NULL,NULL}'; UPDATE wod_results SET set_times = array_fill(60, ARRAY[50]);`},
		{name: "empty set times", sql: resultFixture + setTimesRow("'{}'"), constraint: "wod_results_set_times_check"},
		{name: "time of one set", sql: resultFixture + setTimesRow("'{60}'"), constraint: "wod_results_set_times_check"},
		{name: "one set not finished", sql: resultFixture + setTimesRow("'{NULL}'"), constraint: "wod_results_set_times_check"},
		{name: "times of 51 sets", sql: resultFixture + setTimesRow("array_fill(60, ARRAY[51])"), constraint: "wod_results_set_times_check"},
		{name: "set time of 0 s", sql: resultFixture + setTimesRow("'{0,60}'"), constraint: "wod_results_set_times_check"},
		{name: "set time over 1 h", sql: resultFixture + setTimesRow("'{60,3601}'"), constraint: "wod_results_set_times_check"},
		{name: "set times in two dimensions", sql: resultFixture + setTimesRow("'{{60,60},{60,60}}'"), constraint: "wod_results_set_times_check"},
		{name: "set times and a time", sql: resultFixture + setTimesRow("'{60,60}'") + `UPDATE wod_results SET time_seconds = 120;`, constraint: "wod_results_values_check"},
		{name: "set times and reps", sql: resultFixture + setTimesRow("'{60,60}'") + `UPDATE wod_results SET reps = 10;`, constraint: "wod_results_values_check"},
		{name: "set times and rounds", sql: resultFixture + setTimesRow("'{60,60}'") + `UPDATE wod_results SET rounds = 3;`, constraint: "wod_results_values_check"},
		{name: "set times, rounds and reps", sql: resultFixture + setTimesRow("'{60,60}'") + `UPDATE wod_results SET rounds = 3, reps = 10;`, constraint: "wod_results_values_check"},
		{name: "set times and a max", sql: resultFixture + setTimesRow("'{60,60}'") + `UPDATE wod_results SET max_value = 100;`, constraint: "wod_results_values_check"},
		{name: "result of 0 s", sql: resultFixture + resultRow(activityID, userID, wodID, "0"), constraint: "wod_results_time_seconds_check"},
		{name: "result over 4 h", sql: resultFixture + resultRow(activityID, userID, wodID, "14401"), constraint: "wod_results_time_seconds_check"},
		{name: "same wod twice on an activity", sql: resultFixture + resultRow(activityID, userID, wodID, "600") + resultRow(activityID, userID, wodID, "700"), constraint: "wod_results_pkey"},
		{name: "same wod on two activities of a user", sql: resultFixture + otherActivityFixture + resultRow(activityID, userID, wodID, "600") + resultRow(otherActivityID, userID, wodID, "700"), constraint: "wod_results_wod_user_key"},
		{name: "same wod by two users", sql: resultFixture + `INSERT INTO users (id, auth_subject) VALUES ('` + otherUserID + `', 'schema|2'); INSERT INTO activities (id, user_id, sport_code, started_at, duration_seconds) VALUES ('` + otherActivityID + `', '` + otherUserID + `', 'crossfit', '2026-12-02Z', 3600);` + resultRow(activityID, userID, wodID, "600") + resultRow(otherActivityID, otherUserID, wodID, "700")},
		{name: "result of another user than the activity", sql: resultFixture + `INSERT INTO users (id, auth_subject) VALUES ('` + otherUserID + `', 'schema|2');` + resultRow(activityID, otherUserID, wodID, "600"), constraint: "wod_results_activity_fkey"},
		{name: "result of an unknown wod", sql: resultFixture + resultRow(activityID, userID, deadID, "600"), constraint: "wod_results_wod_id_fkey"},
		{name: "negative rounds", sql: resultFixture + countedRow(activityID, userID, wodID, "-1", "0"), constraint: "wod_results_rounds_check"},
		{name: "10001 rounds", sql: resultFixture + countedRow(activityID, userID, wodID, "10001", "0"), constraint: "wod_results_rounds_check"},
		{name: "negative reps", sql: resultFixture + countedRow(activityID, userID, wodID, "0", "-1"), constraint: "wod_results_reps_check"},
		{name: "10001 reps", sql: resultFixture + countedRow(activityID, userID, wodID, "0", "10001"), constraint: "wod_results_reps_check"},
		{name: "deleting an activity with its result", sql: resultFixture + resultRow(activityID, userID, wodID, "600") + `DELETE FROM activities WHERE id = '` + activityID + `'`},
		{name: "deleting a wod with its results", sql: resultFixture + resultRow(activityID, userID, wodID, "600") + `DELETE FROM wods WHERE id = '` + wodID + `'`},

		// participants (000004)
		{name: "active participant", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'active', '2026-12-02Z', NULL)`},
		{name: "abandoned participant", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'abandoned', '2026-12-02Z', '2026-12-03Z')`},
		{name: "abandoned without a date", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'abandoned', '2026-12-02Z', NULL)`, constraint: "participants_abandoned_at_check"},
		{name: "abandon date while active", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'active', '2026-12-02Z', '2026-12-03Z')`, constraint: "participants_abandoned_at_check"},
		{name: "abandoned before joining", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'abandoned', '2026-12-03Z', '2026-12-02Z')`, constraint: "participants_abandoned_after_joined_check"},
		{name: "unknown status", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'excluded', '2026-12-02Z', NULL)`, constraint: "participants_status_check"},
		{name: "joined twice", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'active', '2026-12-02Z', NULL), ('` + challengeID + `', '` + userID + `', 'active', '2026-12-04Z', NULL)`, constraint: "participants_pkey"},

		// deleted_subjects and pending_auth0_deletions (000005)
		{name: "fingerprint of a deleted subject", sql: `INSERT INTO deleted_subjects (fingerprint) VALUES (sha256('email|1'::bytea))`},
		{name: "fingerprint not a SHA-256", sql: `INSERT INTO deleted_subjects (fingerprint) VALUES ('email|1'::bytea)`, constraint: "deleted_subjects_fingerprint_check"},
		{name: "same fingerprint twice", sql: `INSERT INTO deleted_subjects (fingerprint) VALUES (sha256('email|1'::bytea)), (sha256('email|1'::bytea))`, constraint: "deleted_subjects_pkey"},
		{name: "same pending deletion twice", sql: `INSERT INTO pending_auth0_deletions (auth_subject) VALUES ('email|1'), ('email|1')`, constraint: "pending_auth0_deletions_pkey"},

		// worker_runs.task (000016, 000052)
		{name: "run of the purge task", sql: `INSERT INTO worker_runs (task, started_at) VALUES ('purge-deleted-subjects', '2026-12-14Z')`},
		{name: "run of an unknown task", sql: `INSERT INTO worker_runs (task, started_at) VALUES ('sync', '2026-12-14Z')`, constraint: "worker_runs_task_check"},
		{name: "run of an unknown outcome", sql: `INSERT INTO worker_runs (task, started_at, ended_at, outcome) VALUES ('close-weeks', '2026-12-14Z', '2026-12-14Z', 'skipped')`, constraint: "worker_runs_outcome_check"},

		// pending_auth0_deletions.fingerprint (000051)
		{name: "pending deletion with its fingerprint", sql: `INSERT INTO pending_auth0_deletions (auth_subject, fingerprint) VALUES ('email|1', sha256('email|1'::bytea))`},
		{name: "pending deletion fingerprint not 32 bytes", sql: `INSERT INTO pending_auth0_deletions (auth_subject, fingerprint) VALUES ('email|1', 'email|1'::bytea)`, constraint: "pending_auth0_deletions_fingerprint_check"},

		// pending_auth0_deletions.user_id (000018)
		{name: "pending deletion of an account", sql: `INSERT INTO pending_auth0_deletions (auth_subject, user_id) VALUES ('email|1', '` + userID + `')`},
		{name: "pending deletions without an account", sql: `INSERT INTO pending_auth0_deletions (auth_subject) VALUES ('email|1'), ('email|2')`},
		{name: "same account pending twice", sql: `INSERT INTO pending_auth0_deletions (auth_subject, user_id) VALUES ('email|1', '` + userID + `'), ('email|2', '` + userID + `')`, constraint: "pending_auth0_deletions_user_id_key"},
		{name: "pending deletion of an unknown account", sql: `INSERT INTO pending_auth0_deletions (auth_subject, user_id) VALUES ('email|1', gen_random_uuid())`, constraint: "pending_auth0_deletions_user_id_fkey"},

		// pending_auth0_deletions failures (000022)
		{name: "pending deletion blocked by Auth0", sql: `INSERT INTO pending_auth0_deletions (auth_subject, attempts, last_error_code, blocked) VALUES ('email|1', 3, 'auth0_status_400', true)`},
		{name: "pending deletion blocked without an error", sql: `INSERT INTO pending_auth0_deletions (auth_subject, attempts, blocked) VALUES ('email|1', 1, true)`, constraint: "pending_auth0_deletions_blocked_check"},
		{name: "negative attempts", sql: `INSERT INTO pending_auth0_deletions (auth_subject, attempts) VALUES ('email|1', -1)`, constraint: "pending_auth0_deletions_attempts_check"},

		// activities (000006)
		{name: "valid run", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ('` + userID + `', 'run', '2026-12-02Z', 1800, 5000)`},
		{name: "yoga without distance", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ('` + userID + `', 'yoga', '2026-12-02Z', 3600)`},
		{name: "zero distance", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ('` + userID + `', 'run', '2026-12-02Z', 1800, 0)`},
		{name: "other with a label", sql: `INSERT INTO activities (user_id, sport_code, sport_label, started_at, duration_seconds) VALUES ('` + userID + `', 'other', 'Padel', '2026-12-02Z', 3600)`},
		{name: "label bounds included", sql: `INSERT INTO activities (user_id, sport_code, sport_label, started_at, duration_seconds) VALUES ('` + userID + `', 'other', 'Go', '2026-12-02Z', 60), ('` + userID + `', 'other', repeat('a', 40), '2026-12-02Z', 60)`},
		{name: "zero duration", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ('` + userID + `', 'yoga', '2026-12-02Z', 0)`, constraint: "activities_duration_seconds_check"},
		{name: "negative distance", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ('` + userID + `', 'run', '2026-12-02Z', 1800, -1)`, constraint: "activities_distance_meters_check"},
		{name: "negative elevation gain", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, elevation_gain_meters) VALUES ('` + userID + `', 'run', '2026-12-02Z', 1800, 5000, -1)`, constraint: "activities_elevation_gain_meters_check"},
		{name: "unknown source", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, source) VALUES ('` + userID + `', 'yoga', '2026-12-02Z', 60, 'fitbit')`, constraint: "activities_source_check"},
		{name: "other without a label", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ('` + userID + `', 'other', '2026-12-02Z', 60)`, constraint: "activities_sport_label_by_sport"},
		{name: "label on a catalogue sport", sql: `INSERT INTO activities (user_id, sport_code, sport_label, started_at, duration_seconds) VALUES ('` + userID + `', 'yoga', 'Hatha', '2026-12-02Z', 60)`, constraint: "activities_sport_label_by_sport"},
		{name: "label too short", sql: `INSERT INTO activities (user_id, sport_code, sport_label, started_at, duration_seconds) VALUES ('` + userID + `', 'other', 'P', '2026-12-02Z', 60)`, constraint: "activities_sport_label_check"},
		{name: "label too long", sql: `INSERT INTO activities (user_id, sport_code, sport_label, started_at, duration_seconds) VALUES ('` + userID + `', 'other', repeat('a', 41), '2026-12-02Z', 60)`, constraint: "activities_sport_label_check"},
		{name: "unknown sport", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ('` + userID + `', 'curling', '2026-12-02Z', 60)`, constraint: "activities_sport_code_fkey"},
		{name: "unknown user", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ('00000000-0000-0000-0000-00000000dead', 'yoga', '2026-12-02Z', 60)`, constraint: "activities_user_id_fkey"},
		{name: "same idempotency key twice", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, idempotency_key) VALUES ('` + userID + `', 'yoga', '2026-12-02Z', 60, 'k1'), ('` + userID + `', 'yoga', '2026-12-03Z', 60, 'k1')`, constraint: "activities_user_idempotency_key_key"},
		{name: "same external id twice", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, external_id) VALUES ('` + userID + `', 'yoga', '2026-12-02Z', 60, 'x1'), ('` + userID + `', 'yoga', '2026-12-03Z', 60, 'x1')`, constraint: "activities_source_external_id_key"},
		{name: "keys optional", sql: `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ('` + userID + `', 'yoga', '2026-12-02Z', 60), ('` + userID + `', 'yoga', '2026-12-02Z', 60)`},

		// week_closure and elimination (000007)
		{name: "closed week", sql: `INSERT INTO week_closure VALUES ('` + challengeID + `', 1, '2026-12-08 05:00Z')`},
		{name: "week closed twice", sql: `INSERT INTO week_closure VALUES ('` + challengeID + `', 1, '2026-12-08 05:00Z'), ('` + challengeID + `', 1, '2026-12-08 06:00Z')`, constraint: "week_closure_pkey"},
		{name: "week 0 closed", sql: `INSERT INTO week_closure VALUES ('` + challengeID + `', 0, '2026-12-08 05:00Z')`, constraint: "week_closure_week_number_check"},
		{name: "closure of an unknown challenge", sql: `INSERT INTO week_closure VALUES ('00000000-0000-0000-0000-00000000dead', 1, '2026-12-08 05:00Z')`, constraint: "week_closure_challenge_id_fkey"},
		{name: "elimination", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 2, 4000, 6000)`},
		{name: "eliminated twice", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 2, 4000, 6000), ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 3, 0, 7000)`, constraint: "elimination_pkey"},
		{name: "elimination in week 0", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 0, 4000, 6000)`, constraint: "elimination_week_number_check"},
		{name: "elimination in week 1", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 1, 999, 1000)`},
		{name: "negative distance run", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 2, -1, 6000)`, constraint: "elimination_distance_meters_check"},
		{name: "negative required distance", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 2, 0, -1)`, constraint: "elimination_required_meters_check"},
		{name: "elimination from an unknown category", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + deadID + `', '` + userID + `', 2, 4000, 6000)`, constraint: "elimination_category_fkey"},
		{name: "elimination of a non-participant", sql: eliminationFixture + `INSERT INTO users (id, auth_subject) VALUES ('` + otherUserID + `', 'schema|2');INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + otherUserID + `', 2, 4000, 6000)`, constraint: "elimination_participant_fkey"},
		{name: "category of another challenge", sql: eliminationFixture + otherChallengeFixture + `INSERT INTO participants VALUES ('` + otherChallengeID + `', '` + userID + `', 'active', '2026-12-02Z', NULL);INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + otherChallengeID + `', '` + categoryID + `', '` + userID + `', 2, 4000, 6000)`, constraint: "elimination_category_fkey"},
		{name: "category that is not an elimination", sql: eliminationFixture + `INSERT INTO categories (id, challenge_id, type, position) VALUES ('` + timeCategoryID + `', '` + challengeID + `', 'cumulative_time', 1);INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + timeCategoryID + `', '` + userID + `', 2, 4000, 6000)`, constraint: "elimination_category_fkey"},
		{name: "another category type recorded", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, category_type, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 'cumulative_time', 2, 4000, 6000)`, constraint: "elimination_category_type_check"},
		{name: "elimination of an unknown user", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + deadID + `', 2, 4000, 6000)`, constraint: "elimination_participant_fkey"},
		{name: "deleting a category with eliminations", sql: eliminationFixture + `INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('` + challengeID + `', '` + categoryID + `', '` + userID + `', 2, 4000, 6000); DELETE FROM categories WHERE id = '` + categoryID + `'`, constraint: "elimination_category_fkey"},

		// result_snapshot (000008)
		{name: "snapshot of a category", sql: eliminationFixture + snapshotRow(categoryID, challengeID, "elimination")},
		{name: "category snapshotted twice", sql: eliminationFixture + snapshotRow(categoryID, challengeID, "elimination") + snapshotRow(categoryID, challengeID, "elimination"), constraint: "result_snapshot_pkey"},
		{name: "snapshot of an unknown category", sql: snapshotRow(deadID, challengeID, "elimination"), constraint: "result_snapshot_category_fkey"},
		{name: "snapshot with another challenge", sql: eliminationFixture + otherChallengeFixture + snapshotRow(categoryID, otherChallengeID, "elimination"), constraint: "result_snapshot_category_fkey"},
		{name: "snapshot with another type", sql: eliminationFixture + snapshotRow(categoryID, challengeID, "cumulative_time"), constraint: "result_snapshot_category_fkey"},
		{name: "deleting a category with a snapshot", sql: eliminationFixture + snapshotRow(categoryID, challengeID, "elimination") + `DELETE FROM categories WHERE id = '` + categoryID + `'`, constraint: "result_snapshot_category_fkey"},
		// invitations and invitation_recipients (000009)
		{name: "invitation", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "NULL")},
		{name: "revoked invitation", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "'2026-12-02Z'")},
		{name: "token hash not a SHA-256", sql: invitationRow(invitationID, `'t1'::bytea`, "'2026-12-08 05:00Z'", "NULL"), constraint: "invitations_token_hash_check"},
		{name: "same token twice", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "NULL") + invitationRow(otherInvitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "NULL"), constraint: "invitations_token_hash_key"},
		{name: "expired at creation", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-01Z'", "NULL"), constraint: "invitations_expires_after_created_check"},
		{name: "revoked before creation", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "'2026-11-30Z'"), constraint: "invitations_revoked_after_created_check"},
		{name: "invitation to an unknown challenge", sql: `INSERT INTO invitations (challenge_id, invited_by, token_hash, expires_at, created_at) VALUES ('` + deadID + `', '` + userID + `', sha256('t1'::bytea), '2026-12-08 05:00Z', '2026-12-01Z')`, constraint: "invitations_challenge_id_fkey"},
		{name: "invitation by an unknown user", sql: `INSERT INTO invitations (challenge_id, invited_by, token_hash, expires_at, created_at) VALUES ('` + challengeID + `', '` + deadID + `', sha256('t1'::bytea), '2026-12-08 05:00Z', '2026-12-01Z')`, constraint: "invitations_invited_by_fkey"},
		{name: "recipient of an unknown invitation", sql: recipientRow(userID), constraint: "invitation_recipients_invitation_id_fkey"},
		{name: "recipient", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "NULL") + recipientRow(userID)},
		{name: "recipient linked twice", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "NULL") + recipientRow(userID) + recipientRow(userID), constraint: "invitation_recipients_pkey"},
		{name: "unknown recipient", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "NULL") + recipientRow(deadID), constraint: "invitation_recipients_user_id_fkey"},
		{name: "deleting an invitation with recipients", sql: invitationRow(invitationID, `sha256('t1'::bytea)`, "'2026-12-08 05:00Z'", "NULL") + recipientRow(userID) + `DELETE FROM invitations WHERE id = '` + invitationID + `'`, constraint: "invitation_recipients_invitation_id_fkey"},

		// admin_actions (000019)
		{name: "admin action", sql: adminActionRow("'challenge.update'", "'challenge'", "ARRAY['"+challengeID+"']::uuid[]", `'{"weeks": 2}'`, "'abc'")},
		{name: "admin action without values nor challenge", sql: `INSERT INTO admin_actions (admin_id, created_at, action, target_type, target_id, reason) VALUES ('` + userID + `', '2026-12-02Z', 'user.block', 'user', '` + userID + `', 'abc')`},
		{name: "admin action by an unknown admin", sql: `INSERT INTO admin_actions (admin_id, created_at, action, target_type, target_id, reason) VALUES ('` + deadID + `', '2026-12-02Z', 'user.block', 'user', '` + userID + `', 'abc')`, constraint: "admin_actions_admin_id_fkey"},
		{name: "admin action of free text", sql: adminActionRow("'Changed the weeks'", "'challenge'", "'{}'", "NULL", "'abc'"), constraint: "admin_actions_action_check"},
		{name: "admin action of 65 characters", sql: adminActionRow("repeat('a', 65)", "'challenge'", "'{}'", "NULL", "'abc'"), constraint: "admin_actions_action_check"},
		{name: "admin action on a wod (000036)", sql: adminActionRow("'wod.delete'", "'wod'", "ARRAY['"+challengeID+"']::uuid[]", "NULL", "'abc'")},
		{name: "admin action on an unknown target type", sql: adminActionRow("'team.update'", "'team'", "'{}'", "NULL", "'abc'"), constraint: "admin_actions_target_type_check"},
		{name: "admin action touching a null challenge", sql: adminActionRow("'challenge.update'", "'challenge'", "ARRAY[NULL]::uuid[]", "NULL", "'abc'"), constraint: "admin_actions_challenge_ids_check"},
		{name: "admin action new value not an object", sql: adminActionRow("'challenge.update'", "'challenge'", "'{}'", "'[2]'", "'abc'"), constraint: "admin_actions_new_value_check"},
		{name: "admin action old value not an object", sql: `INSERT INTO admin_actions (admin_id, created_at, action, target_type, target_id, old_value, reason) VALUES ('` + userID + `', '2026-12-02Z', 'challenge.update', 'challenge', '` + challengeID + `', '"2"', 'abc')`, constraint: "admin_actions_old_value_check"},
		{name: "reason of 2 characters", sql: adminActionRow("'challenge.update'", "'challenge'", "'{}'", "NULL", "'ab'"), constraint: "admin_actions_reason_check"},
		{name: "reason of 500 characters", sql: adminActionRow("'challenge.update'", "'challenge'", "'{}'", "NULL", "repeat('é', 500)")},
		{name: "reason of 501 characters", sql: adminActionRow("'challenge.update'", "'challenge'", "'{}'", "NULL", "repeat('é', 501)"), constraint: "admin_actions_reason_check"},

		// creator_exercises (000056)
		{name: "exercise with its bounds", sql: exerciseRow(userID, "repeat('é', 60)", "reps") + exerciseRow(userID, "'Ab'", "meters") + exerciseRow(userID, "'Sled'", "calories")},
		{name: "exercise taking a load", sql: `INSERT INTO creator_exercises (user_id, name, unit, takes_load) VALUES ('` + userID + `', 'Sled push', 'meters', true)`},
		{name: "exercise taking a height", sql: `INSERT INTO creator_exercises (user_id, name, unit, takes_height) VALUES ('` + userID + `', 'Box step-up', 'reps', true)`},
		{name: "exercise taking a load and a height", sql: `INSERT INTO creator_exercises (user_id, name, unit, takes_load, takes_height) VALUES ('` + userID + `', 'Weighted box jump', 'reps', true, true)`, constraint: "creator_exercises_load_or_height"},
		{name: "exercise name of 1 character", sql: exerciseRow(userID, "'A'", "reps"), constraint: "creator_exercises_name_check"},
		{name: "exercise name of 61 characters", sql: exerciseRow(userID, "repeat('a', 61)", "reps"), constraint: "creator_exercises_name_check"},
		{name: "exercise of an unknown unit", sql: exerciseRow(userID, "'Sled push'", "kilograms"), constraint: "creator_exercises_unit_check"},
		{name: "exercise of an unknown user", sql: exerciseRow(deadID, "'Sled push'", "meters"), constraint: "creator_exercises_user_id_fkey"},
		{name: "same exercise name for two users", sql: `INSERT INTO users (id, auth_subject) VALUES ('` + otherUserID + `', 'schema|2');` + exerciseRow(userID, "'Sled push'", "meters") + exerciseRow(otherUserID, "'Sled push'", "meters")},
		{name: "same exercise name twice for a user", sql: exerciseRow(userID, "'Sled push'", "meters") + exerciseRow(userID, "'Sled push'", "reps"), constraint: "creator_exercises_user_name_key"},
		{name: "same exercise name in another case", sql: exerciseRow(userID, "'Sled push'", "meters") + exerciseRow(userID, "'SLED PUSH'", "meters"), constraint: "creator_exercises_user_name_key"},

		// No cascade: a challenge is only soft-deleted, and the rows of a deleted
		// account are erased by the code, never by the database.
		{name: "deleting a challenge with participants", sql: `INSERT INTO participants VALUES ('` + challengeID + `', '` + userID + `', 'active', '2026-12-02Z', NULL); DELETE FROM challenges WHERE id = '` + challengeID + `'`, constraint: "participants_challenge_id_fkey"},
		{name: "deleting a user who created a challenge", sql: `DELETE FROM users WHERE id = '` + userID + `'`, constraint: "challenges_created_by_fkey"},
		{name: "deleting a challenge with a wod", sql: wod + `DELETE FROM challenges WHERE id = '` + challengeID + `'`, constraint: "wods_challenge_id_fkey"},
		{name: "deleting a user who published a wod", sql: `INSERT INTO users (id, auth_subject) VALUES ('` + otherUserID + `', 'schema|2');` + wodRow("DEFAULT", challengeID, "2026-12-01", "NULL", otherUserID) + `DELETE FROM users WHERE id = '` + otherUserID + `'`, constraint: "wods_created_by_fkey"},
		{name: "deleting a user who created an exercise", sql: `INSERT INTO users (id, auth_subject) VALUES ('` + otherUserID + `', 'schema|2');` + exerciseRow(otherUserID, "'Sled push'", "meters") + `DELETE FROM users WHERE id = '` + otherUserID + `'`, constraint: "creator_exercises_user_id_fkey"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := inRolledBackTx(t, pool, fixture+tt.sql)
			var pgErr *pgconn.PgError
			switch {
			case tt.constraint == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tt.constraint == "":
			case !errors.As(err, &pgErr):
				t.Fatalf("error = %v, want constraint %s", err, tt.constraint)
			case pgErr.ConstraintName != tt.constraint:
				t.Fatalf("constraint %q (%s), want %s", pgErr.ConstraintName, pgErr.Message, tt.constraint)
			}
		})
	}
}

// TestNotNull checks the columns the service must always set: the join
// date, without a default (set from platform/clock), and the format of a WOD
// (000061).
func TestNotNull(t *testing.T) {
	pool := testdb.New(t)
	tests := []struct {
		name   string
		sql    string
		column string
	}{
		{name: "participation without a join date", sql: `INSERT INTO participants (challenge_id, user_id) VALUES ('` + challengeID + `', '` + userID + `')`, column: "joined_at"},
		{name: "wod without a format", sql: wod + `UPDATE wods SET format = NULL`, column: "format"},
		{name: "wod without parts", sql: wod + `UPDATE wods SET parts = NULL`, column: "parts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := inRolledBackTx(t, pool, fixture+tt.sql)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23502" || pgErr.ColumnName != tt.column {
				t.Fatalf("error = %v, want %s NOT NULL", err, tt.column)
			}
		})
	}
}

// TestReferenceSportDefault: a challenge written without its reference
// sport, as by the version deployed before 000013, gets run.
func TestReferenceSportDefault(t *testing.T) {
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), fixture); err != nil {
		t.Fatal(err)
	}
	var reference string
	if err := pool.QueryRow(t.Context(), "SELECT reference_sport FROM challenges WHERE id = $1", challengeID).Scan(&reference); err != nil {
		t.Fatal(err)
	}
	if reference != "run" {
		t.Fatalf("reference sport %q, want run by default", reference)
	}
}

// TestQueryIndexes checks that each query of the deletion of an account
// filtering by user (000011), each read of the admin and the recompute
// (000023), and each read of the results of a WOD (000039), can use the index
// made for it. The test tables are tiny, so
// sequential scans are disabled: the plan then shows whether an index serves
// the query at all.
func TestQueryIndexes(t *testing.T) {
	pool := testdb.New(t)
	tests := []struct {
		name  string
		query string
		index string
	}{
		{name: "activities", query: "DELETE FROM activities WHERE user_id = '" + userID + "'", index: "activities_user_id_idx"},
		{name: "creator roles", query: "DELETE FROM challenge_creators WHERE user_id = '" + userID + "'", index: "challenge_creators_user_id_idx"},
		{name: "challenges created (LastCreatorChallenges)", query: "SELECT challenge_id FROM challenge_creators WHERE user_id = '" + userID + "'", index: "challenge_creators_user_id_idx"},
		{name: "eliminations", query: "DELETE FROM elimination WHERE user_id = '" + userID + "'", index: "elimination_user_id_challenge_id_idx"},
		// The check of elimination_participant_fkey when a participation is deleted.
		{name: "elimination of a participation", query: "SELECT 1 FROM elimination WHERE challenge_id = '" + challengeID + "' AND user_id = '" + userID + "'", index: "elimination_user_id_challenge_id_idx"},
		{name: "invitations", query: "DELETE FROM invitations WHERE invited_by = '" + userID + "'", index: "invitations_invited_by_idx"},
		{name: "dashboard activities", query: "SELECT count(*) FROM activities WHERE deleted_at IS NULL AND created_at >= now() - interval '7 days'", index: "activities_created_at_idx"},
		{name: "eliminations of a challenge (ClearResults)", query: "DELETE FROM elimination WHERE challenge_id = '" + challengeID + "'", index: "elimination_challenge_id_idx"},
		{name: "invitations of a challenge (Reschedule)", query: "UPDATE invitations SET expires_at = now() WHERE challenge_id = '" + challengeID + "' AND revoked_at IS NULL", index: "invitations_challenge_id_idx"},
		{name: "admin list of challenges", query: "SELECT id FROM challenges ORDER BY created_at DESC, id DESC LIMIT 51", index: "challenges_created_at_id_idx"},
		{name: "admin list of accounts", query: "SELECT id FROM users ORDER BY created_at DESC, id DESC LIMIT 51", index: "users_created_at_id_idx"},
		// The WODs of a challenge, in creation order within a day (SC-API-695).
		{name: "wods of a challenge", query: "SELECT id FROM wods WHERE challenge_id = '" + challengeID + "' ORDER BY day, created_at", index: "wods_challenge_day_created_at_idx"},
		// The leaderboard of a WOD (SC-API-491), a WOD entered once per user,
		// and the cascade from wods.
		{name: "results of a wod", query: "SELECT user_id FROM wod_results WHERE wod_id = '" + wodID + "'", index: "wod_results_wod_user_key"},
		// The results of an activity, and the cascade from activities.
		{name: "results of an activity", query: "SELECT wod_id FROM wod_results WHERE activity_id = '" + activityID + "'", index: "wod_results_pkey"},
		// The list of a user's exercises (SC-API-760) and their erasure
		// (SC-API-761).
		{name: "exercises of a user", query: "SELECT name FROM creator_exercises WHERE user_id = '" + userID + "' ORDER BY created_at DESC", index: "creator_exercises_user_name_key"},
		{name: "erasure of a user's exercises", query: "DELETE FROM creator_exercises WHERE user_id = '" + userID + "'", index: "creator_exercises_user_name_key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(t.Context()) }()
			if _, err := tx.Exec(t.Context(), "SET LOCAL enable_seqscan = off"); err != nil {
				t.Fatal(err)
			}
			var plan string
			if err := tx.QueryRow(t.Context(), "EXPLAIN (FORMAT JSON) "+tt.query).Scan(&plan); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(plan, `"Index Name": "`+tt.index+`"`) {
				t.Fatalf("plan of %q does not use %s: %s", tt.query, tt.index, plan)
			}
		})
	}
}

// TestRenameElimination applies 000012 to rows recorded as run_elimination,
// then rolls it back: the category, its eliminations and its snapshot follow
// the type both ways.
func TestRenameElimination(t *testing.T) {
	pool, _ := testdb.NewEmpty(t)
	ups := migrationFiles(t, "up")
	i := slices.Index(ups, "000012_rename_elimination_category.up.sql")
	if i < 0 {
		t.Fatal("no 000012 up migration")
	}
	run(t, pool, ups[:i], false)
	if _, err := pool.Exec(t.Context(), fixture+strings.ReplaceAll(eliminationFixture, "'elimination'", "'run_elimination'")+
		`INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters) VALUES ('`+challengeID+`', '`+categoryID+`', '`+userID+`', 2, 4000, 6000);`+
		snapshotRow(categoryID, challengeID, "run_elimination")); err != nil {
		t.Fatal(err)
	}

	types := func() []string {
		t.Helper()
		var category, elimination, snapshot string
		if err := pool.QueryRow(t.Context(), `SELECT
			(SELECT type FROM categories WHERE id = $1),
			(SELECT category_type FROM elimination WHERE category_id = $1),
			(SELECT category_type FROM result_snapshot WHERE category_id = $1)`, categoryID).Scan(&category, &elimination, &snapshot); err != nil {
			t.Fatal(err)
		}
		return []string{category, elimination, snapshot}
	}

	run(t, pool, []string{ups[i]}, false)
	if got, want := types(), []string{"elimination", "elimination", "elimination"}; !slices.Equal(got, want) {
		t.Fatalf("types after up = %v, want %v", got, want)
	}
	run(t, pool, []string{"000012_rename_elimination_category.down.sql"}, false)
	if got, want := types(), []string{"run_elimination", "run_elimination", "run_elimination"}; !slices.Equal(got, want) {
		t.Fatalf("types after down = %v, want %v", got, want)
	}
}

// TestDropRepetitionsRefusesData applies 000026 on the schema of 000025:
// remaining repetitions, or a category of a repetitions elimination (of a deleted
// challenge too), make it fail without changing anything; with neither, it
// drops both tables.
func TestDropRepetitionsRefusesData(t *testing.T) {
	const drop = "000026_drop_repetitions_and_exercises.up.sql"
	eliminationCategory := func(params string) string {
		return `INSERT INTO categories (id, challenge_id, type, position, params) VALUES ('` + categoryID + `', '` + challengeID + `', 'elimination', 3, '` + params + `');`
	}
	tests := []struct {
		name string
		data string
		err  string // in the error of the migration; empty: applied
	}{
		{name: "no data"},
		{name: "unrelated category", data: eliminationCategory(`{"factors": {"run": 1}}`)},
		{
			name: "repetitions of an activity",
			data: `INSERT INTO activities (id, user_id, sport_code, started_at, duration_seconds) VALUES ('` + activityID + `', '` + userID + `', 'crossfit', '2026-12-02Z', 3600);
				INSERT INTO activity_repetitions VALUES ('` + activityID + `', 'burpee', 10);`,
			err: "activity_repetitions is not empty",
		},
		{name: "exercise of an elimination", data: eliminationCategory(`{"exercise": "burpee"}`), err: "exercise or step_repetitions"},
		{
			name: "repetitions step of a deleted challenge",
			data: eliminationCategory(`{"step_repetitions": 10}`) + `UPDATE challenges SET deleted_at = '2026-12-03Z';`,
			err:  "exercise or step_repetitions",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool, _ := testdb.NewEmpty(t)
			ups := migrationFiles(t, "up")
			i := slices.Index(ups, drop)
			if i < 0 {
				t.Fatal("no 000026 up migration")
			}
			run(t, pool, ups[:i], false)
			if _, err := pool.Exec(t.Context(), fixture+tt.data); err != nil {
				t.Fatal(err)
			}
			const counts = `SELECT (SELECT count(*) FROM activity_repetitions)::text || ' ' || (SELECT count(*) FROM exercises)::text`
			var before string
			if err := pool.QueryRow(t.Context(), counts).Scan(&before); err != nil {
				t.Fatal(err)
			}

			sql, err := os.ReadFile(drop)
			if err != nil {
				t.Fatal(err)
			}
			_, err = pool.Exec(t.Context(), string(sql))

			if tt.err == "" {
				if err != nil {
					t.Fatalf("apply %s: %v", drop, err)
				}
				var left int
				if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('activity_repetitions', 'exercises')`).Scan(&left); err != nil {
					t.Fatal(err)
				}
				if left != 0 {
					t.Fatalf("%d of the two tables left, want both dropped", left)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("apply %s: error %v, want one with %q", drop, err, tt.err)
			}
			var after string
			if err := pool.QueryRow(t.Context(), counts).Scan(&after); err != nil {
				t.Fatalf("repetitions or exercises table gone after the refusal: %v", err)
			}
			if after != before {
				t.Fatalf("repetitions and exercises = %s after the refusal, want %s", after, before)
			}
		})
	}
}

// TestDownThenUp rolls every migration back, newest first, checks that
// nothing but the empty schema remains, then applies them again.
func TestDownThenUp(t *testing.T) {
	pool := testdb.New(t) // every up applied
	run(t, pool, migrationFiles(t, "down"), true)

	var tables, functions int
	if err := pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM pg_tables WHERE schemaname = 'public'),
		(SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public')`).Scan(&tables, &functions); err != nil {
		t.Fatal(err)
	}
	if tables != 0 || functions != 0 {
		t.Fatalf("%d tables and %d functions left after every down, want none", tables, functions)
	}

	run(t, pool, migrationFiles(t, "up"), false)
	if err := inRolledBackTx(t, pool, fixture); err != nil {
		t.Fatalf("schema unusable after down then up: %v", err)
	}
}

// TestAddWODTimeCapsDownKeepsData rolls 000038 back, on the schema of 000039,
// with a WOD time cap or a part without a score type: refused, the data and
// the columns kept.
func TestAddWODTimeCapsDownKeepsData(t *testing.T) {
	// The WOD wodID before 000040, without a format.
	const wod = `INSERT INTO wods (id, challenge_id, day, description, created_by) VALUES ('` + wodID + `', '` + challengeID + `', '2026-12-01', 'For time', '` + userID + `');`
	tests := []struct {
		name string
		data string
		err  string // in the error of the rollback
	}{
		{name: "wod with a time cap", data: wod + `UPDATE wods SET time_cap_seconds = 1200;`, err: "a WOD has a time cap"},
		{name: "part of a fixed duration", data: wod + modeRow("NULL", "600", "true", "NULL", "NULL"), err: `"score_type"`},
		{name: "capped part for time", data: wod + modeRow("NULL", "NULL", "false", "480", "100"), err: `"score_type"`},
		{name: "part for time without a cap", data: wod + modeRow("NULL", "NULL", "false", "NULL", "NULL"), err: `"score_type"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := upTo(t, "000040_add_wod_formats.up.sql")
			if _, err := pool.Exec(t.Context(), fixture+tt.data); err != nil {
				t.Fatal(err)
			}
			sql, err := os.ReadFile("000038_add_wod_time_caps.down.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("rollback error %v, want one with %s", err, tt.err)
			}
			const kept = `SELECT count(*) FROM wods w LEFT JOIN wod_parts p ON p.wod_id = w.id
				WHERE w.time_cap_seconds IS NOT NULL OR p.score_type IS NULL`
			var rows int
			if err := pool.QueryRow(t.Context(), kept).Scan(&rows); err != nil {
				t.Fatalf("columns gone after the refusal: %v", err)
			}
			if rows != 1 {
				t.Fatalf("%d WODs or parts kept after the refusal, want 1", rows)
			}
		})
	}
}

// TestAddWODFormatsDownKeepsData rolls 000040 back, on the schema of 000042,
// with a typed WOD or a result with rounds or reps: refused, the data and the
// columns kept.
func TestAddWODFormatsDownKeepsData(t *testing.T) {
	const untyped = `UPDATE wods SET format = NULL;`
	tests := []struct {
		name string
		data string
		err  string // in the error of the rollback
	}{
		{name: "typed wod", data: oldWOD + typed("'tabata'", "'total'", "NULL", "NULL"), err: "a WOD has a format"},
		{name: "result with rounds", data: oldWOD + activityFixture + untyped + resultRow(activityID, userID, wodID, "NULL") + `UPDATE wod_results SET rounds = 5;`, err: "rounds or reps"},
		{name: "result with reps", data: oldWOD + activityFixture + untyped + resultRow(activityID, userID, wodID, "NULL") + `UPDATE wod_results SET reps = 25;`, err: "rounds or reps"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := upTo(t, "000043_require_wod_format.up.sql")
			if _, err := pool.Exec(t.Context(), fixture+tt.data); err != nil {
				t.Fatal(err)
			}
			sql, err := os.ReadFile("000040_add_wod_formats.down.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("rollback error %v, want one with %s", err, tt.err)
			}
			const kept = `SELECT (SELECT count(*) FROM wods WHERE format IS NOT NULL) + (SELECT count(*) FROM wod_results WHERE rounds IS NOT NULL OR reps IS NOT NULL)`
			var rows int
			if err := pool.QueryRow(t.Context(), kept).Scan(&rows); err != nil {
				t.Fatalf("columns gone after the refusal: %v", err)
			}
			if rows != 1 {
				t.Fatalf("%d typed WODs or results kept after the refusal, want 1", rows)
			}
		})
	}
}

// TestWODDescriptionOptionalDown rolls 000041 back, on the schema before
// 000048, once a WOD has no description: refused, the WOD kept without one.
func TestWODDescriptionOptionalDown(t *testing.T) {
	pool := upTo(t, "000048_require_wod_description.up.sql")
	if _, err := pool.Exec(t.Context(), fixture+oldWODRow("DEFAULT", challengeID, "2026-12-01", "NULL", userID)); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000041_make_wod_description_optional.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), `"description"`) {
		t.Fatalf("rollback error %v, want one on description", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE description IS NULL`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d WODs without description kept after the refusal (%v), want 1", rows, err)
	}
}

// TestRequireWODDescriptionRefusesData applies 000048 on a WOD without a
// description: refused, the WOD kept without one.
func TestRequireWODDescriptionRefusesData(t *testing.T) {
	pool := upTo(t, "000048_require_wod_description.up.sql")
	if _, err := pool.Exec(t.Context(), fixture+oldWODRow("DEFAULT", challengeID, "2026-12-01", "NULL", userID)); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000048_require_wod_description.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a WOD has no description") {
		t.Fatalf("migration error %v, want one with a WOD has no description", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE description IS NULL`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d WODs without description kept after the refusal (%v), want 1", rows, err)
	}
}

// TestRequireWODFormatRefusesData applies 000043 on a WOD without a format:
// refused, the WOD kept without one.
func TestRequireWODFormatRefusesData(t *testing.T) {
	pool := upTo(t, "000043_require_wod_format.up.sql")
	if _, err := pool.Exec(t.Context(), fixture+oldWOD+`UPDATE wods SET format = NULL;`); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000043_require_wod_format.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a WOD has no format") {
		t.Fatalf("migration error %v, want one with a WOD has no format", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE format IS NULL`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d WODs without a format kept after the refusal (%v), want 1", rows, err)
	}
}

// TestSeveralWODsADayDown rolls 000045 back once a day has two WODs:
// refused, both WODs kept.
func TestSeveralWODsADayDown(t *testing.T) {
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), fixture+wod+wodRow("DEFAULT", challengeID, "2026-12-01", "NULL", userID)); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000045_allow_several_wods_a_day.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "several WODs a day") {
		t.Fatalf("rollback error %v, want one with several WODs a day", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods`).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("%d WODs kept after the refusal (%v), want 2", rows, err)
	}
}

// TestMoveWODPartsIntoWODs applies 000046, then rolls it back, on a WOD with
// a description and a WOD without: each takes the kind and coach note of its
// part, and the description of its part after its own; the rollback gives
// back the original descriptions.
func TestMoveWODPartsIntoWODs(t *testing.T) {
	pool := upTo(t, "000046_move_wod_parts_into_wods.up.sql")
	const other = "00000000-0000-0000-0000-0000000000d2"
	data := fixture + oldWOD + `UPDATE wods SET description = 'For time';` + labeledPart("1", "'A'", "'metcon'", "'Go'") +
		oldWODRow("'"+other+"'", challengeID, "2026-12-02", "NULL", userID) +
		`INSERT INTO wod_parts (wod_id, position, description) VALUES ('` + other + `', 1, 'Row');`
	if _, err := pool.Exec(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000046_move_wod_parts_into_wods.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		id, description string
		kind, coachNote *string
	}{
		{id: wodID, description: "For time\n\nSquats", kind: new("metcon"), coachNote: new("Go")},
		{id: other, description: "Row"},
	}
	for _, tt := range tests {
		var (
			description     string
			kind, coachNote *string
		)
		if err := pool.QueryRow(t.Context(), `SELECT description, kind, coach_note FROM wods WHERE id = $1`, tt.id).Scan(&description, &kind, &coachNote); err != nil {
			t.Fatal(err)
		}
		if description != tt.description || !reflect.DeepEqual(kind, tt.kind) || !reflect.DeepEqual(coachNote, tt.coachNote) {
			t.Fatalf("wod %s = (%q, %v, %v), want (%q, %v, %v)", tt.id, description, kind, coachNote, tt.description, tt.kind, tt.coachNote)
		}
	}

	down, err := os.ReadFile("000046_move_wod_parts_into_wods.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(down)); err != nil {
		t.Fatal(err)
	}
	var back []*string
	if err := pool.QueryRow(t.Context(), `SELECT array_agg(description ORDER BY day) FROM wods`).Scan(&back); err != nil {
		t.Fatal(err)
	}
	if want := []*string{new("For time"), nil}; !reflect.DeepEqual(back, want) {
		t.Fatalf("descriptions after the rollback %v, want the originals %v", back, want)
	}
}

// TestMoveWODPartsIntoWODsRefusesData applies 000046 on a WOD of two parts:
// refused, the WOD kept without a kind.
func TestMoveWODPartsIntoWODsRefusesData(t *testing.T) {
	pool := upTo(t, "000046_move_wod_parts_into_wods.up.sql")
	if _, err := pool.Exec(t.Context(), fixture+oldWOD+partRow("1", "'Run'")+partRow("2", "'Row'")); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000046_move_wod_parts_into_wods.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a WOD has several parts") {
		t.Fatalf("migration error %v, want one with a WOD has several parts", err)
	}
	var columns int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.columns WHERE table_name = 'wods' AND column_name = 'kind'`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("%d kind columns after the refusal (%v), want 0", columns, err)
	}
}

// TestAddMaxWODsDown rolls 000047 back once a WOD is a Max: refused, the WOD
// kept with its unit.
func TestAddMaxWODsDown(t *testing.T) {
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), fixture+wod+`UPDATE wods SET format = 'max', max_unit = 'kg'`); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000047_add_max_wods.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a WOD is a Max") {
		t.Fatalf("rollback error %v, want one with a WOD is a Max", err)
	}
	var unit string
	if err := pool.QueryRow(t.Context(), `SELECT max_unit FROM wods WHERE format = 'max'`).Scan(&unit); err != nil || unit != "kg" {
		t.Fatalf("max unit %q after the refusal (%v), want kg", unit, err)
	}
}

// TestAddMaxResultsDown checks the rollback of 000049 refuses to drop the
// value of a Max result.
func TestAddMaxResultsDown(t *testing.T) {
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), fixture+resultFixture+maxRow("102.5", "false")); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000049_add_max_results.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a result is of a Max") {
		t.Fatalf("rollback error %v, want one with a result is of a Max", err)
	}
	var value float64
	if err := pool.QueryRow(t.Context(), `SELECT max_value FROM wod_results`).Scan(&value); err != nil || value != 102.5 {
		t.Fatalf("max value %v after the refusal (%v), want 102.5", value, err)
	}
}

// TestDropWODKind checks wods.kind is gone since 000053 (Q-X).
func TestDropWODKind(t *testing.T) {
	pool := testdb.New(t)
	var columns int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.columns WHERE table_name = 'wods' AND column_name = 'kind'`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("%d kind columns (%v), want 0", columns, err)
	}
}

// TestAllowTimedMaxWODsDown rolls 000054 back once a Max has a time given:
// refused, the WOD kept with it.
func TestAllowTimedMaxWODsDown(t *testing.T) {
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), fixture+wod+`UPDATE wods SET format = 'max', max_unit = 'kg', duration_seconds = 600`); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000054_allow_timed_max_wods.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a Max WOD has a duration") {
		t.Fatalf("rollback error %v, want one with a Max WOD has a duration", err)
	}
	var duration int
	if err := pool.QueryRow(t.Context(), `SELECT duration_seconds FROM wods WHERE format = 'max'`).Scan(&duration); err != nil || duration != 600 {
		t.Fatalf("time given %d after the refusal (%v), want 600", duration, err)
	}
}

// TestRequireWODTitleOrDescriptionDown rolls 000055 back, on the schema before
// 000061, once a WOD has a title and no description: refused, the WOD kept
// without one.
func TestRequireWODTitleOrDescriptionDown(t *testing.T) {
	pool := upTo(t, "000061_drop_old_wod_model.up.sql")
	if _, err := pool.Exec(t.Context(), fixture+wodRow("DEFAULT", challengeID, "2026-12-01", "'Fran'", userID)); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000055_require_wod_title_or_description.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a WOD has no description") {
		t.Fatalf("rollback error %v, want one with a WOD has no description", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE description IS NULL`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d WODs without description kept after the refusal (%v), want 1", rows, err)
	}
}

// TestDropWODTitleOrDescriptionDown rolls 000060 back once a WOD has
// neither a title nor a description: refused, the WOD kept without them.
func TestDropWODTitleOrDescriptionDown(t *testing.T) {
	pool := upTo(t, "000061_drop_old_wod_model.up.sql")
	if _, err := pool.Exec(t.Context(), fixture+wodRow("DEFAULT", challengeID, "2026-12-01", "NULL", userID)); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000060_drop_wod_title_or_description.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a WOD has no title nor description") {
		t.Fatalf("rollback error %v, want one with a WOD has no title nor description", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE title IS NULL AND description IS NULL`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d WODs without title nor description kept after the refusal (%v), want 1", rows, err)
	}
}

// TestAddWODExercisesDown rolls 000057 back once a WOD has parts or a start
// interval: refused, the WOD kept with them.
func TestAddWODExercisesDown(t *testing.T) {
	for name, change := range map[string]string{
		"parts":          `UPDATE wods SET parts = '[]'`,
		"start interval": `UPDATE wods SET parts = NULL, start_interval_seconds = 60`,
	} {
		t.Run(name, func(t *testing.T) {
			pool := testdb.New(t)
			// 000066 and 000058 first, as migrate down does.
			optionalParts, err := os.ReadFile("000066_require_wod_parts.down.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), string(optionalParts)+fixture+wod+change); err != nil {
				t.Fatal(err)
			}
			if err := rollBackMaxInInches(t, pool); err != nil {
				t.Fatal(err)
			}
			sql, err := os.ReadFile("000057_add_wod_exercises.down.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a WOD has exercises or a start interval") {
				t.Fatalf("rollback error %v, want one with a WOD has exercises or a start interval", err)
			}
			var kept int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE parts IS NOT NULL OR start_interval_seconds IS NOT NULL`).Scan(&kept); err != nil || kept != 1 {
				t.Fatalf("%d WODs kept with their %s after the refusal (%v), want 1", kept, name, err)
			}
		})
	}
}

// TestRequireWODPartsRefusesData applies 000066 with a WOD without parts:
// refused, the WOD kept without them.
func TestRequireWODPartsRefusesData(t *testing.T) {
	pool := upTo(t, "000066_require_wod_parts.up.sql")
	if _, err := pool.Exec(t.Context(), fixture+wod+`UPDATE wods SET parts = NULL`); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000066_require_wod_parts.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "contains null values") {
		t.Fatalf("migration error %v, want one with contains null values", err)
	}
	var kept int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE parts IS NULL`).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("%d WODs without parts kept after the refusal (%v), want 1", kept, err)
	}
}

// TestAllowMaxWODsInInchesDown rolls 000058 back once a Max is in inches:
// refused, the WOD kept with its unit.
func TestAllowMaxWODsInInchesDown(t *testing.T) {
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), fixture+wod+`UPDATE wods SET format = 'max', max_unit = 'in'`); err != nil {
		t.Fatal(err)
	}
	if err := rollBackMaxInInches(t, pool); err == nil || !strings.Contains(err.Error(), "a Max is in inches") {
		t.Fatalf("rollback error %v, want one with a Max is in inches", err)
	}
	var unit string
	if err := pool.QueryRow(t.Context(), `SELECT max_unit FROM wods WHERE format = 'max'`).Scan(&unit); err != nil || unit != "in" {
		t.Fatalf("max unit %q after the refusal (%v), want in", unit, err)
	}
}

// TestAddWODSetTimesDown rolls 000059 back once a result has set times:
// refused, the result kept with them.
func TestAddWODSetTimesDown(t *testing.T) {
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), fixture+resultFixture+setTimesRow("'{60,NULL}'")); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("000059_add_wod_set_times.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), "a result has set times") {
		t.Fatalf("rollback error %v, want one with a result has set times", err)
	}
	var kept int
	if err := pool.QueryRow(t.Context(), `SELECT cardinality(set_times) FROM wod_results`).Scan(&kept); err != nil || kept != 2 {
		t.Fatalf("%d set times kept after the refusal (%v), want 2", kept, err)
	}
}

// rollBackMaxInInches runs the rollback of 000058 on pool.
func rollBackMaxInInches(t *testing.T, pool *pgxpool.Pool) error {
	t.Helper()
	sql, err := os.ReadFile("000058_allow_max_wods_in_inches.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(t.Context(), string(sql))
	return err
}

// TestDropOldWODModel applies 000061 on a WOD of the former model, then rolls
// it back: the WOD keeps its row and its challenge the WOD category alone,
// the rest goes; the rollback takes the former writes again.
func TestDropOldWODModel(t *testing.T) {
	pool := upTo(t, "000061_drop_old_wod_model.up.sql")
	const attendance = `INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'attendance', 6);`
	data := fixture + resultFixture + partRow("1", "'Row'") + attendance +
		`UPDATE wods SET description = 'For time'; INSERT INTO categories (challenge_id, type, position) VALUES ('` + challengeID + `', 'wod', 7);`
	if _, err := pool.Exec(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	run(t, pool, []string{"000061_drop_old_wod_model.up.sql"}, false)
	var left string
	if err := pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT count(*) FROM wods), (SELECT string_agg(type, ',') FROM categories),
		to_regclass('wod_parts'), to_regclass('wod_scores'),
		(SELECT column_name FROM information_schema.columns WHERE table_name = 'wods' AND column_name = 'description'))`).Scan(&left); err != nil || left != "1 wod" {
		t.Fatalf("left %q (%v), want one WOD, the WOD category and nothing of the former model", left, err)
	}

	run(t, pool, []string{"000061_drop_old_wod_model.down.sql"}, false)
	const partID = "00000000-0000-0000-0000-0000000000e1"
	if _, err := pool.Exec(t.Context(), attendance+`UPDATE wods SET format = NULL, description = 'For time';
INSERT INTO wod_parts (id, wod_id, position, description, score_type, load_unit) VALUES ('`+partID+`', '`+wodID+`', 1, 'Max', 'load', 'kg');
INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, load_grams, rx) VALUES ('`+activityID+`', '`+userID+`', '`+partID+`', 'load', 100000, true);`); err != nil {
		t.Fatalf("former writes refused after the rollback: %v", err)
	}
}

// TestDropOldWODModelRefusesData applies 000061 on a score by part, a WOD
// without a format or a frozen result of Attendance: refused, the former
// model kept.
func TestDropOldWODModelRefusesData(t *testing.T) {
	const scoredPart = `INSERT INTO wod_parts (wod_id, position, description, score_type) VALUES ('` + wodID + `', 1, 'Row', 'reps');
INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, reps, rx) SELECT '` + activityID + `', '` + userID + `', id, 'reps', 10, true FROM wod_parts;`
	for want, data := range map[string]string{
		"a score by part is left": scoredPart,
		"a WOD has no format":     `UPDATE wods SET format = NULL;`,
		"a result of Attendance is frozen": `INSERT INTO categories (id, challenge_id, type, position) VALUES ('` + categoryID + `', '` + challengeID + `', 'attendance', 6);` +
			snapshotRow(categoryID, challengeID, "attendance"),
	} {
		t.Run(want, func(t *testing.T) {
			pool := upTo(t, "000061_drop_old_wod_model.up.sql")
			if _, err := pool.Exec(t.Context(), fixture+resultFixture+data); err != nil {
				t.Fatal(err)
			}
			sql, err := os.ReadFile("000061_drop_old_wod_model.up.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), string(sql)); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("migration error %v, want one with %s", err, want)
			}
			var kept bool
			if err := pool.QueryRow(t.Context(), `SELECT to_regclass('wod_scores') IS NOT NULL AND to_regclass('wod_parts') IS NOT NULL`).Scan(&kept); err != nil || !kept {
				t.Fatalf("former tables kept after the refusal: %t (%v), want true", kept, err)
			}
		})
	}
}

// upTo is an empty database with every up migration before file applied.
func upTo(t *testing.T, file string) *pgxpool.Pool {
	t.Helper()
	pool, _ := testdb.NewEmpty(t)
	ups := migrationFiles(t, "up")
	index := slices.Index(ups, file)
	if index < 0 {
		t.Fatalf("no up migration %s", file)
	}
	run(t, pool, ups[:index], false)
	return pool
}

func inRolledBackTx(t *testing.T, pool *pgxpool.Pool, sql string) error {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	// Without arguments, pgx uses the simple protocol: several statements.
	_, err = tx.Exec(t.Context(), sql)
	return err
}

func migrationFiles(t *testing.T, direction string) []string {
	t.Helper()
	files, err := filepath.Glob("*." + direction + ".sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no %s migration: %v", direction, err)
	}
	slices.Sort(files)
	return files
}

func run(t *testing.T, pool *pgxpool.Pool, files []string, reverse bool) {
	t.Helper()
	if reverse {
		slices.Reverse(files)
	}
	for _, f := range files {
		sql, err := os.ReadFile(f) //nolint:gosec // migrations of this repository
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), string(sql)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}
}

// TestAddSportsDownKeepsTheSportsInUse rolls 000020 back: a sport of an
// activity (deleted or not), the reference of a challenge or a factor frozen
// in a category stays, with its values; once unused, all three go, and the
// up seeds them again.
func TestAddSportsDownKeepsTheSportsInUse(t *testing.T) {
	pool := testdb.New(t) // every up applied
	// 000020 runs on the catalogue it was written for: with its suggested
	// factors, which 000034 dropped.
	run(t, pool, []string{"000034_drop_distance_factors.down.sql"}, false)
	if _, err := pool.Exec(t.Context(), fixture+otherChallengeFixture+`
		UPDATE challenges SET reference_sport = 'paragliding' WHERE id = '`+otherChallengeID+`';
		INSERT INTO categories (id, challenge_id, type, position, params) VALUES ('`+categoryID+`', '`+challengeID+`', 'cumulative_distance', 2, '{"factors": {"run": 1, "hyrox": 1}}');
		INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, source, deleted_at)
		VALUES ('`+userID+`', 'crossfit', '2026-12-02Z', 3600, 'manual', '2026-12-03Z');`); err != nil {
		t.Fatal(err)
	}
	rows := func() []string {
		t.Helper()
		r, err := pool.Query(t.Context(), `SELECT code || ' ' || distance_mode || ' ' || coalesce(suggested_factor::text, '-') || ' ' || elevation_allowed::text
			FROM sports WHERE code IN ('crossfit', 'hyrox', 'paragliding') ORDER BY code`)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var got []string
		for r.Next() {
			var row string
			if err := r.Scan(&row); err != nil {
				t.Fatal(err)
			}
			got = append(got, row)
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		return got
	}
	seeded := []string{"crossfit none - false", "hyrox required 1.00 false", "paragliding required 0.30 false"}
	// 000032 made the distance of hyrox optional: a sport kept keeps it.
	kept := []string{"crossfit none - false", "hyrox optional 1.00 false", "paragliding required 0.30 false"}

	// 000026 already dropped the exercises that named crossfit, so 000020
	// is rolled back alone.
	down := []string{"000020_add_crossfit_hyrox_paragliding.down.sql"}
	up := []string{"000020_add_crossfit_hyrox_paragliding.up.sql"}
	run(t, pool, down, false)
	if got := rows(); !slices.Equal(got, kept) {
		t.Fatalf("sports after down = %v, want every one in use kept: %v", got, kept)
	}
	run(t, pool, up, false)
	if got := rows(); !slices.Equal(got, kept) {
		t.Fatalf("sports after up again = %v, want %v", got, kept)
	}

	if _, err := pool.Exec(t.Context(), `DELETE FROM activities; DELETE FROM categories;
		UPDATE challenges SET reference_sport = 'run';`); err != nil {
		t.Fatal(err)
	}
	run(t, pool, down, false)
	if got := rows(); len(got) != 0 {
		t.Fatalf("sports after down = %v, want the unused ones removed", got)
	}
	run(t, pool, up, false)
	if got := rows(); !slices.Equal(got, seeded) {
		t.Fatalf("sports after up = %v, want %v", got, seeded)
	}
}

// TestHyroxDistanceOptional applies 000032 and rolls it back: the up is
// refused while a challenge, deleted or not, has hyrox as its reference
// sport; the down, while a hyrox activity not deleted has no distance. A
// refusal changes nothing.
func TestHyroxDistanceOptional(t *testing.T) {
	const (
		up   = "000032_make_hyrox_distance_optional.up.sql"
		down = "000032_make_hyrox_distance_optional.down.sql"
	)
	hyroxActivity := func(distance, deletedAt string) string {
		return `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, source, deleted_at)
			VALUES ('` + userID + `', 'hyrox', '2026-12-02Z', 3600, ` + distance + `, 'manual', ` + deletedAt + `);`
	}
	tests := []struct {
		name      string
		data      string
		migration string
		wantMode  string
		wantErr   string // in the error of the migration; empty: applied
	}{
		{name: "down without data", migration: down, wantMode: "required"},
		{name: "down with a distance", data: hyroxActivity("8000", "NULL"), migration: down, wantMode: "required"},
		{name: "down with a deleted activity without distance", data: hyroxActivity("NULL", "'2026-12-03Z'"), migration: down, wantMode: "required"},
		{name: "down with an activity without distance", data: hyroxActivity("NULL", "NULL"), migration: down, wantMode: "optional", wantErr: "a hyrox activity has no distance"},
		{name: "up again", migration: up, wantMode: "optional"},
		{name: "up with hyrox as a reference", data: `UPDATE challenges SET reference_sport = 'hyrox';`, migration: up, wantMode: "required", wantErr: "hyrox as its reference sport"},
		{
			name:      "up with hyrox as the reference of a deleted challenge",
			data:      `UPDATE challenges SET reference_sport = 'hyrox', deleted_at = '2026-12-03Z';`,
			migration: up, wantMode: "required", wantErr: "hyrox as its reference sport",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := testdb.New(t) // every up applied
			setup := fixture + tt.data
			if tt.migration == up {
				// The up runs from the state its down leaves.
				setup = `UPDATE sports SET distance_mode = 'required' WHERE code = 'hyrox';` + setup
			}
			if _, err := pool.Exec(t.Context(), setup); err != nil {
				t.Fatal(err)
			}
			migration, err := os.ReadFile(tt.migration)
			if err != nil {
				t.Fatal(err)
			}
			_, err = pool.Exec(t.Context(), string(migration))
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("migration error = %v, want %q", err, tt.wantErr)
			}
			var mode string
			if err := pool.QueryRow(t.Context(), `SELECT distance_mode FROM sports WHERE code = 'hyrox'`).Scan(&mode); err != nil {
				t.Fatal(err)
			}
			if mode != tt.wantMode {
				t.Fatalf("distance mode of hyrox = %s, want %s", mode, tt.wantMode)
			}
		})
	}
}

// TestEliminationFirstWeekMinimum applies 000033 from the state its down
// leaves: a challenge already started, deleted or not, keeps the former rule
// (0: week 1 not judged), one that starts later gets the minimum of 1 km, as
// one inserted afterwards without the column (the code still running during
// the deployment).
func TestEliminationFirstWeekMinimum(t *testing.T) {
	pool := testdb.New(t) // every up applied
	for _, file := range []string{"000033_add_elimination_first_week_minimum.down.sql", "000033_add_elimination_first_week_minimum.up.sql"} {
		if file == "000033_add_elimination_first_week_minimum.up.sql" {
			challenge := func(title, startsAt, deletedAt string) string {
				return `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, deleted_at)
					VALUES ('` + title + `', 'public', 'UTC', ` + startsAt + `, now() + interval '30 days', '` + userID + `', ` + deletedAt + `);`
			}
			setup := fixture +
				challenge("started", "now() - interval '1 second'", "NULL") +
				challenge("started and deleted", "now() - interval '1 day'", "now()") +
				challenge("upcoming", "now() + interval '1 day'", "NULL")
			if _, err := pool.Exec(t.Context(), setup); err != nil {
				t.Fatal(err)
			}
		}
		migration, err := Files.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), string(migration)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('created during the deployment', 'public', 'UTC', now() - interval '1 day', now() + interval '30 days', '`+userID+`')`); err != nil {
		t.Fatal(err)
	}
	for title, want := range map[string]int{"started": 0, "started and deleted": 0, "upcoming": 1000, "created during the deployment": 1000} {
		var got int
		if err := pool.QueryRow(t.Context(), `SELECT elimination_first_week_min_meters FROM challenges WHERE title = $1`, title).Scan(&got); err != nil {
			t.Fatalf("%s: %v", title, err)
		}
		if got != want {
			t.Errorf("minimum of week 1 of the challenge %q = %d m, want %d", title, got, want)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE challenges SET elimination_first_week_min_meters = -1`); err == nil || !strings.Contains(err.Error(), "challenges_elimination_first_week_min_meters_check") {
		t.Fatalf("negative minimum: error = %v, want the check constraint", err)
	}
}

// TestDropDistanceFactors rolls 000034 back and applies it again: the down
// gives every sport its suggested factor of the catalogue back (1 for a sport
// added since, with a distance; none without) and its constraints; the up
// drops the factors frozen in the categories, their other settings kept, and
// the column.
func TestDropDistanceFactors(t *testing.T) {
	const (
		up   = "000034_drop_distance_factors.up.sql"
		down = "000034_drop_distance_factors.down.sql"
	)
	pool := testdb.New(t) // every up applied
	if _, err := pool.Exec(t.Context(), `INSERT INTO sports (code, distance_mode) VALUES ('canoe', 'required'), ('dance', 'none')`); err != nil {
		t.Fatal(err)
	}
	column := func(query string) []string {
		t.Helper()
		rows, err := pool.Query(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	run(t, pool, []string{down}, false)
	want := []string{
		"canoe 1.00", "climbing -", "crossfit -", "dance -", "hike 1.00", "hyrox 1.00", "other 1.00", "paragliding 0.30",
		"ride 0.30", "roller 0.50", "rowing 0.50", "run 1.00", "strength -", "swim 1.00", "walk 1.00", "xc_ski 0.50", "yoga -",
	}
	if got := column(`SELECT code || ' ' || coalesce(suggested_factor::text, '-') FROM sports ORDER BY code`); !slices.Equal(got, want) {
		t.Fatalf("suggested factors after down = %v, want %v", got, want)
	}
	for statement, constraint := range map[string]string{
		`INSERT INTO sports (code, distance_mode, suggested_factor) VALUES ('kayak', 'none', 1)`:     "sports_suggested_factor_by_mode",
		`INSERT INTO sports (code, distance_mode, suggested_factor) VALUES ('kayak', 'required', 3)`: "sports_suggested_factor_check",
	} {
		var pgErr *pgconn.PgError
		if err := inRolledBackTx(t, pool, statement); !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Fatalf("%s: error = %v, want constraint %s", statement, err, constraint)
		}
	}

	if _, err := pool.Exec(t.Context(), fixture+`
		INSERT INTO categories (challenge_id, type, position, params) VALUES
		('`+challengeID+`', 'cumulative_distance', 2, '{"factors": {"run": 1, "ride": 0.3}}'),
		('`+challengeID+`', 'points', 3, '{"criteria": ["longest_distance"], "podium": 5, "factors": {"run": 1}}'),
		('`+challengeID+`', 'elimination', 4, '{"step_meters": 2000}')`); err != nil {
		t.Fatal(err)
	}
	run(t, pool, []string{up}, false)
	want = []string{
		`cumulative_distance {}`,
		`points {"podium": 5, "criteria": ["longest_distance"]}`,
		`elimination {"step_meters": 2000}`,
	}
	if got := column(`SELECT type || ' ' || params::text FROM categories ORDER BY position`); !slices.Equal(got, want) {
		t.Fatalf("categories after up = %v, want %v", got, want)
	}
	if got := column(`SELECT column_name::text FROM information_schema.columns WHERE table_name = 'sports' AND column_name = 'suggested_factor'`); len(got) != 0 {
		t.Fatalf("columns %v after up, want suggested_factor dropped", got)
	}
}

// TestEliminationProgressRanking applies 000035 from the state its down
// leaves: a challenge already finished, deleted or not, keeps the ranking by
// cumulative distance (false); one running or upcoming, as one inserted
// afterwards without the column, ranks by total progress (true).
func TestEliminationProgressRanking(t *testing.T) {
	pool := testdb.New(t) // every up applied
	for _, file := range []string{"000035_add_elimination_progress_ranking.down.sql", "000035_add_elimination_progress_ranking.up.sql"} {
		if file == "000035_add_elimination_progress_ranking.up.sql" {
			challenge := func(title, startsAt, endsAt, deletedAt string) string {
				return `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, deleted_at)
					VALUES ('` + title + `', 'public', 'UTC', ` + startsAt + `, ` + endsAt + `, '` + userID + `', ` + deletedAt + `);`
			}
			setup := fixture +
				challenge("finished", "now() - interval '60 days'", "now() - interval '1 second'", "NULL") +
				challenge("finished and deleted", "now() - interval '60 days'", "now() - interval '1 day'", "now()") +
				challenge("running", "now() - interval '1 day'", "now() + interval '1 day'", "NULL") +
				challenge("upcoming", "now() + interval '1 day'", "now() + interval '30 days'", "NULL")
			if _, err := pool.Exec(t.Context(), setup); err != nil {
				t.Fatal(err)
			}
		}
		migration, err := Files.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), string(migration)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('created during the deployment', 'public', 'UTC', now(), now() + interval '30 days', '`+userID+`')`); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"finished": false, "finished and deleted": false, "running": true, "upcoming": true, "created during the deployment": true}
	for title, progress := range want {
		var got bool
		if err := pool.QueryRow(t.Context(), `SELECT elimination_progress_ranking FROM challenges WHERE title = $1`, title).Scan(&got); err != nil {
			t.Fatalf("%s: %v", title, err)
		}
		if got != progress {
			t.Errorf("progress ranking of the challenge %q = %t, want %t", title, got, progress)
		}
	}
}

// TestRefreezeRideFactorResults applies 000063: the results frozen in an
// ended challenge whose reference sport has no factor, with a cumulative
// distance or the longest distance criterion of the Points and a ride of a
// participant in its window, are cleared; every other stays, and so do the
// closed weeks (README §2.4, SC-API-793).
func TestRefreezeRideFactorResults(t *testing.T) {
	pool := upTo(t, "000063_refreeze_ride_factor_results.up.sql")
	cases := []struct {
		title     string
		reference string
		category  string
		params    string
		window    string
		deleted   bool
		abandoned bool
		cleared   bool
	}{
		{title: "run challenge with a cumulative distance", reference: "run", category: "cumulative_distance", params: "{}", cleared: true},
		{title: "run challenge with the longest distance of the Points", reference: "run", category: "points", params: `{"criteria": ["longest_duration", "longest_distance"], "podium": 5}`, cleared: true},
		{title: "the ride of a participant who left", reference: "run", category: "cumulative_distance", params: "{}", abandoned: true, cleared: true},
		{title: "points without the longest distance", reference: "run", category: "points", params: `{"criteria": ["longest_duration"], "podium": 5}`},
		{title: "ride challenge", reference: "ride", category: "cumulative_distance", params: "{}"},
		{title: "time only", reference: "run", category: "cumulative_time", params: "{}"},
		{title: "the ride outside the window", reference: "run", category: "cumulative_distance", params: "{}", window: "'2026-11-01 05:00Z', '2026-11-15 05:00Z'"},
		{title: "deleted challenge", reference: "run", category: "cumulative_distance", params: "{}", deleted: true},
	}
	// The fixture user rides 30 km on 2026-12-02, and a deleted ride on
	// 2026-12-03; the other user only the deleted one.
	data := `INSERT INTO users (id, auth_subject) VALUES ('` + userID + `', 'schema|1'), ('` + otherUserID + `', 'schema|2');
		INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ('` + userID + `', 'ride', '2026-12-02Z', 3600, 30000);
		INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, deleted_at) VALUES ('` + otherUserID + `', 'ride', '2026-12-03Z', 3600, 30000, '2026-12-04Z');`
	for _, tt := range cases {
		window := cmp.Or(tt.window, "'2026-12-01 05:00Z', '2026-12-15 05:00Z'")
		deletedAt := "NULL"
		if tt.deleted {
			deletedAt = "'2026-12-16Z'"
		}
		status, abandonedAt := "active", "NULL"
		if tt.abandoned {
			status, abandonedAt = "abandoned", "'2026-12-10Z'"
		}
		data += `WITH c AS (INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, reference_sport, deleted_at)
				VALUES ('` + tt.title + `', 'public', 'America/Montreal', ` + window + `, '` + userID + `', '` + tt.reference + `', ` + deletedAt + `) RETURNING id),
			cat AS (INSERT INTO categories (challenge_id, type, position, params) SELECT id, '` + tt.category + `', 1, '` + tt.params + `' FROM c RETURNING id, challenge_id, type),
			p AS (INSERT INTO participants (challenge_id, user_id, joined_at, status, abandoned_at) SELECT id, '` + userID + `', '2026-11-01Z', '` + status + `', ` + abandonedAt + ` FROM c),
			w AS (INSERT INTO week_closure SELECT id, 1, '2026-12-08 12:00Z' FROM c)
			INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) SELECT id, challenge_id, type, '{"entries": []}', '2026-12-15 12:00Z' FROM cat;`
	}
	// A run challenge of the other user, whose only ride is deleted: the ride
	// of the fixture user, not a participant, does not count either.
	data += `WITH c AS (INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('deleted ride', 'public', 'America/Montreal', '2026-12-01 05:00Z', '2026-12-15 05:00Z', '` + userID + `') RETURNING id),
		cat AS (INSERT INTO categories (challenge_id, type, position) SELECT id, 'cumulative_distance', 1 FROM c RETURNING id, challenge_id, type),
		p AS (INSERT INTO participants (challenge_id, user_id, joined_at) SELECT id, '` + otherUserID + `', '2026-11-01Z' FROM c)
		INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) SELECT id, challenge_id, type, '{"entries": []}', '2026-12-15 12:00Z' FROM cat;`
	// A run challenge of three categories, with an elimination recorded:
	// every snapshot goes, so that finalize-challenges freezes it again, and
	// the elimination stays.
	data += `WITH c AS (INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('three categories', 'public', 'America/Montreal', '2026-12-01 05:00Z', '2026-12-15 05:00Z', '` + userID + `') RETURNING id),
		cat AS (INSERT INTO categories (challenge_id, type, position) SELECT id, kind, position FROM c,
			(VALUES ('cumulative_time', 1), ('cumulative_distance', 2), ('elimination', 3)) AS kinds (kind, position) RETURNING id, challenge_id, type),
		p AS (INSERT INTO participants (challenge_id, user_id, joined_at) SELECT id, '` + userID + `', '2026-11-01Z' FROM c),
		w AS (INSERT INTO week_closure SELECT id, 1, '2026-12-08 12:00Z' FROM c)
		INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) SELECT id, challenge_id, type, '{"entries": []}', '2026-12-15 12:00Z' FROM cat;
		INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters)
			SELECT cat.challenge_id, cat.id, '` + userID + `', 2, 500, 2000 FROM categories cat JOIN challenges c ON c.id = cat.challenge_id WHERE c.title = 'three categories' AND cat.type = 'elimination';`
	if _, err := pool.Exec(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"000063_refreeze_ride_factor_results.up.sql", "000063_refreeze_ride_factor_results.down.sql"} {
		sql, err := Files.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), string(sql)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	counts := func(title string) (frozen, closed int) {
		if err := pool.QueryRow(t.Context(), `SELECT
				(SELECT count(*) FROM result_snapshot rs WHERE rs.challenge_id = c.id),
				(SELECT count(*) FROM week_closure wc WHERE wc.challenge_id = c.id)
			FROM challenges c WHERE c.title = $1`, title).Scan(&frozen, &closed); err != nil {
			t.Fatal(err)
		}
		return frozen, closed
	}
	for _, tt := range cases {
		frozen, closed := counts(tt.title)
		if (frozen == 0) != tt.cleared || closed != 1 {
			t.Errorf("%s: %d frozen results and %d closed weeks, want them cleared %t and the week kept", tt.title, frozen, closed, tt.cleared)
		}
	}
	if frozen, _ := counts("deleted ride"); frozen != 1 {
		t.Errorf("deleted ride: %d frozen results, want 1 kept", frozen)
	}
	var eliminations int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM elimination`).Scan(&eliminations); err != nil {
		t.Fatal(err)
	}
	if frozen, closed := counts("three categories"); frozen != 0 || closed != 1 || eliminations != 1 {
		t.Errorf("three categories: %d frozen results, %d closed weeks, %d eliminations, want none, 1 and 1", frozen, closed, eliminations)
	}
}

// TestRefreezeWalkPaceResults applies 000065: the results frozen in an ended
// challenge whose reference sport has no pace cap, with a cumulative time or
// a time criterion of the Points and a walk of a participant in its window
// slower than 4 km/h, are cleared; every other stays, and so do the closed
// weeks (README §2.4 bis, SC-API-794).
func TestRefreezeWalkPaceResults(t *testing.T) {
	pool := upTo(t, "000065_refreeze_walk_pace_results.up.sql")
	// Each case has its own month from January 2026: its window from the 1st
	// to the 15th, the walk of the fixture user on the 2nd (on the 20th
	// outside the window).
	cases := []struct {
		title       string
		reference   string
		category    string
		params      string
		seconds     int
		meters      string
		day         string
		walkDeleted bool
		deleted     bool
		abandoned   bool
		cleared     bool
	}{
		{title: "run challenge with a slow walk", reference: "run", category: "cumulative_time", cleared: true},
		{title: "the longest duration of the Points", reference: "run", category: "points", params: `{"criteria": ["longest_duration"], "podium": 5}`, cleared: true},
		{title: "the session count of the Points", reference: "run", category: "points", params: `{"criteria": ["session_count"], "podium": 5, "min_session_seconds": 1200}`, cleared: true},
		{title: "the walk of a participant who left", reference: "run", category: "cumulative_time", abandoned: true, cleared: true},
		{title: "just above the cap", reference: "run", category: "cumulative_time", seconds: 8101, cleared: true},
		{title: "at the cap", reference: "run", category: "cumulative_time", seconds: 8100},
		{title: "at the cap rounded half up", reference: "run", category: "cumulative_time", seconds: 8101, meters: "9001"},
		{title: "points without a time criterion", reference: "run", category: "points", params: `{"criteria": ["longest_distance"], "podium": 5}`},
		{title: "walk challenge", reference: "walk", category: "cumulative_time"},
		{title: "a walk without distance", reference: "run", category: "cumulative_time", meters: "NULL"},
		{title: "the walk outside the window", reference: "run", category: "cumulative_time", day: "20"},
		{title: "a deleted walk", reference: "run", category: "cumulative_time", walkDeleted: true},
		{title: "deleted challenge", reference: "run", category: "cumulative_time", deleted: true},
	}
	data := `INSERT INTO users (id, auth_subject) VALUES ('` + userID + `', 'schema|1'), ('` + otherUserID + `', 'schema|2');`
	for index, tt := range cases {
		month := fmt.Sprintf("%d-%02d-", 2026+index/12, index%12+1)
		walkDeletedAt := "NULL"
		if tt.walkDeleted {
			walkDeletedAt = "'" + month + "03Z'"
		}
		data += `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, deleted_at)
			VALUES ('` + userID + `', 'walk', '` + month + cmp.Or(tt.day, "02") + `Z', ` + strconv.Itoa(cmp.Or(tt.seconds, 14400)) + `, ` + cmp.Or(tt.meters, "9000") + `, ` + walkDeletedAt + `);`
		deletedAt := "NULL"
		if tt.deleted {
			deletedAt = "'" + month + "16Z'"
		}
		status, abandonedAt := "active", "NULL"
		if tt.abandoned {
			status, abandonedAt = "abandoned", "'"+month+"10Z'"
		}
		data += `WITH c AS (INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, reference_sport, deleted_at)
				VALUES ('` + tt.title + `', 'public', 'America/Montreal', '` + month + `01 05:00Z', '` + month + `15 05:00Z', '` + userID + `', '` + tt.reference + `', ` + deletedAt + `) RETURNING id),
			cat AS (INSERT INTO categories (challenge_id, type, position, params) SELECT id, '` + tt.category + `', 1, '` + cmp.Or(tt.params, "{}") + `' FROM c RETURNING id, challenge_id, type),
			p AS (INSERT INTO participants (challenge_id, user_id, joined_at, status, abandoned_at) SELECT id, '` + userID + `', '2025-12-01Z', '` + status + `', ` + abandonedAt + ` FROM c),
			w AS (INSERT INTO week_closure SELECT id, 1, '` + month + `08 12:00Z' FROM c)
			INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) SELECT id, challenge_id, type, '{"entries": []}', '` + month + `15 12:00Z' FROM cat;`
	}
	// A run challenge of the other user in the month of the first case: the
	// slow walk of the fixture user, not a participant, does not count.
	data += `WITH c AS (INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('not a participant', 'public', 'America/Montreal', '2026-01-01 05:00Z', '2026-01-15 05:00Z', '` + userID + `') RETURNING id),
		cat AS (INSERT INTO categories (challenge_id, type, position) SELECT id, 'cumulative_time', 1 FROM c RETURNING id, challenge_id, type),
		p AS (INSERT INTO participants (challenge_id, user_id, joined_at) SELECT id, '` + otherUserID + `', '2025-12-01Z' FROM c)
		INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) SELECT id, challenge_id, type, '{"entries": []}', '2026-01-15 12:00Z' FROM cat;`
	// A run challenge of three categories in June 2025, with a slow walk and
	// an elimination recorded: every snapshot goes, so that
	// finalize-challenges freezes it again, and the elimination stays.
	data += `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ('` + userID + `', 'walk', '2025-06-02Z', 14400, 9000);
		WITH c AS (INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('three categories', 'public', 'America/Montreal', '2025-06-01 05:00Z', '2025-06-15 05:00Z', '` + userID + `') RETURNING id),
		cat AS (INSERT INTO categories (challenge_id, type, position) SELECT id, kind, position FROM c,
			(VALUES ('cumulative_time', 1), ('cumulative_distance', 2), ('elimination', 3)) AS kinds (kind, position) RETURNING id, challenge_id, type),
		p AS (INSERT INTO participants (challenge_id, user_id, joined_at) SELECT id, '` + userID + `', '2025-05-01Z' FROM c),
		w AS (INSERT INTO week_closure SELECT id, 1, '2025-06-08 12:00Z' FROM c)
		INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) SELECT id, challenge_id, type, '{"entries": []}', '2025-06-15 12:00Z' FROM cat;
		INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters)
			SELECT cat.challenge_id, cat.id, '` + userID + `', 2, 500, 2000 FROM categories cat JOIN challenges c ON c.id = cat.challenge_id WHERE c.title = 'three categories' AND cat.type = 'elimination';`
	if _, err := pool.Exec(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"000065_refreeze_walk_pace_results.up.sql", "000065_refreeze_walk_pace_results.down.sql"} {
		sql, err := Files.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), string(sql)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	counts := func(title string) (frozen, closed int) {
		if err := pool.QueryRow(t.Context(), `SELECT
				(SELECT count(*) FROM result_snapshot rs WHERE rs.challenge_id = c.id),
				(SELECT count(*) FROM week_closure wc WHERE wc.challenge_id = c.id)
			FROM challenges c WHERE c.title = $1`, title).Scan(&frozen, &closed); err != nil {
			t.Fatal(err)
		}
		return frozen, closed
	}
	for _, tt := range cases {
		frozen, closed := counts(tt.title)
		if (frozen == 0) != tt.cleared || closed != 1 {
			t.Errorf("%s: %d frozen results and %d closed weeks, want them cleared %t and the week kept", tt.title, frozen, closed, tt.cleared)
		}
	}
	if frozen, _ := counts("not a participant"); frozen != 1 {
		t.Errorf("not a participant: %d frozen results, want 1 kept", frozen)
	}
	var eliminations int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM elimination`).Scan(&eliminations); err != nil {
		t.Fatal(err)
	}
	if frozen, closed := counts("three categories"); frozen != 0 || closed != 1 || eliminations != 1 {
		t.Errorf("three categories: %d frozen results, %d closed weeks, %d eliminations, want none, 1 and 1", frozen, closed, eliminations)
	}
}
