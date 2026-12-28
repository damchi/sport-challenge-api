package apitest

import (
	"context"
	"errors"

	"github.com/damchi/sport-challenge-api/internal/api"
)

// errNotImplemented answers an operation a test did not plan to call.
var errNotImplemented = errors.New("operation not implemented in this test")

// Others completes the handler of one module into a whole
// api.StrictServerInterface, for that module's route tests. Embed it next to
// the handler:
//
//	type server struct {
//		*Handler
//		apitest.Others
//	}
//
// The handler's methods win: they are one level shallower than those of
// Others, which answer every other operation with an error (a 500). A new
// operation of the contract is added here once.
type Others struct{ unimplemented }

var _ api.StrictServerInterface = Others{}

type unimplemented struct{}

func (unimplemented) GetHealth(context.Context, api.GetHealthRequestObject) (api.GetHealthResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetReady(context.Context, api.GetReadyRequestObject) (api.GetReadyResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetMe(context.Context, api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) PatchMe(context.Context, api.PatchMeRequestObject) (api.PatchMeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetSports(context.Context, api.GetSportsRequestObject) (api.GetSportsResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetExercises(context.Context, api.GetExercisesRequestObject) (api.GetExercisesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListMyExercises(context.Context, api.ListMyExercisesRequestObject) (api.ListMyExercisesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) CreateMyExercise(context.Context, api.CreateMyExerciseRequestObject) (api.CreateMyExerciseResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) CreateChallenge(context.Context, api.CreateChallengeRequestObject) (api.CreateChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListChallenges(context.Context, api.ListChallengesRequestObject) (api.ListChallengesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetChallenge(context.Context, api.GetChallengeRequestObject) (api.GetChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UpdateChallenge(context.Context, api.UpdateChallengeRequestObject) (api.UpdateChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) JoinChallenge(context.Context, api.JoinChallengeRequestObject) (api.JoinChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) AbandonChallenge(context.Context, api.AbandonChallengeRequestObject) (api.AbandonChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ExcludeParticipant(context.Context, api.ExcludeParticipantRequestObject) (api.ExcludeParticipantResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) AddCreator(context.Context, api.AddCreatorRequestObject) (api.AddCreatorResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteChallenge(context.Context, api.DeleteChallengeRequestObject) (api.DeleteChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListParticipants(context.Context, api.ListParticipantsRequestObject) (api.ListParticipantsResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteMe(context.Context, api.DeleteMeRequestObject) (api.DeleteMeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) CreateActivity(context.Context, api.CreateActivityRequestObject) (api.CreateActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetActivity(context.Context, api.GetActivityRequestObject) (api.GetActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UpdateActivity(context.Context, api.UpdateActivityRequestObject) (api.UpdateActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteActivity(context.Context, api.DeleteActivityRequestObject) (api.DeleteActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListMyActivities(context.Context, api.ListMyActivitiesRequestObject) (api.ListMyActivitiesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetMyActivityLock(context.Context, api.GetMyActivityLockRequestObject) (api.GetMyActivityLockResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetMyActivitySummary(context.Context, api.GetMyActivitySummaryRequestObject) (api.GetMyActivitySummaryResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListMyActivityWeeks(context.Context, api.ListMyActivityWeeksRequestObject) (api.ListMyActivityWeeksResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListParticipantActivities(context.Context, api.ListParticipantActivitiesRequestObject) (api.ListParticipantActivitiesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListChallengeActivities(context.Context, api.ListChallengeActivitiesRequestObject) (api.ListChallengeActivitiesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetLeaderboard(context.Context, api.GetLeaderboardRequestObject) (api.GetLeaderboardResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetWodLeaderboard(context.Context, api.GetWodLeaderboardRequestObject) (api.GetWodLeaderboardResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetParticipantPoints(context.Context, api.GetParticipantPointsRequestObject) (api.GetParticipantPointsResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetParticipantWeeks(context.Context, api.GetParticipantWeeksRequestObject) (api.GetParticipantWeeksResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) CreateInvitation(context.Context, api.CreateInvitationRequestObject) (api.CreateInvitationResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) OpenInvitation(context.Context, api.OpenInvitationRequestObject) (api.OpenInvitationResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UpdateWod(context.Context, api.UpdateWodRequestObject) (api.UpdateWodResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteWod(context.Context, api.DeleteWodRequestObject) (api.DeleteWodResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListWods(context.Context, api.ListWodsRequestObject) (api.ListWodsResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) CreateWod(context.Context, api.CreateWodRequestObject) (api.CreateWodResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) AcceptInvitation(context.Context, api.AcceptInvitationRequestObject) (api.AcceptInvitationResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetAdminStats(context.Context, api.GetAdminStatsRequestObject) (api.GetAdminStatsResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListAdminChallenges(context.Context, api.ListAdminChallengesRequestObject) (api.ListAdminChallengesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetAdminChallenge(context.Context, api.GetAdminChallengeRequestObject) (api.GetAdminChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UpdateAdminChallenge(context.Context, api.UpdateAdminChallengeRequestObject) (api.UpdateAdminChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) AddAdminParticipant(context.Context, api.AddAdminParticipantRequestObject) (api.AddAdminParticipantResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ExcludeAdminParticipant(context.Context, api.ExcludeAdminParticipantRequestObject) (api.ExcludeAdminParticipantResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ReinstateAdminParticipant(context.Context, api.ReinstateAdminParticipantRequestObject) (api.ReinstateAdminParticipantResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) SetAdminParticipantDivision(context.Context, api.SetAdminParticipantDivisionRequestObject) (api.SetAdminParticipantDivisionResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) AddAdminCreator(context.Context, api.AddAdminCreatorRequestObject) (api.AddAdminCreatorResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) RemoveAdminCreator(context.Context, api.RemoveAdminCreatorRequestObject) (api.RemoveAdminCreatorResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) CreateAdminActivity(context.Context, api.CreateAdminActivityRequestObject) (api.CreateAdminActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetAdminActivity(context.Context, api.GetAdminActivityRequestObject) (api.GetAdminActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UpdateAdminActivity(context.Context, api.UpdateAdminActivityRequestObject) (api.UpdateAdminActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteAdminChallenge(context.Context, api.DeleteAdminChallengeRequestObject) (api.DeleteAdminChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) RestoreAdminChallenge(context.Context, api.RestoreAdminChallengeRequestObject) (api.RestoreAdminChallengeResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) CreateAdminWod(context.Context, api.CreateAdminWodRequestObject) (api.CreateAdminWodResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UpdateAdminWod(context.Context, api.UpdateAdminWodRequestObject) (api.UpdateAdminWodResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteAdminWod(context.Context, api.DeleteAdminWodRequestObject) (api.DeleteAdminWodResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteAdminActivity(context.Context, api.DeleteAdminActivityRequestObject) (api.DeleteAdminActivityResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListAdminUsers(context.Context, api.ListAdminUsersRequestObject) (api.ListAdminUsersResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) GetAdminUser(context.Context, api.GetAdminUserRequestObject) (api.GetAdminUserResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListAdminUserChallenges(context.Context, api.ListAdminUserChallengesRequestObject) (api.ListAdminUserChallengesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListAdminUserActivities(context.Context, api.ListAdminUserActivitiesRequestObject) (api.ListAdminUserActivitiesResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) SearchAdminUsers(context.Context, api.SearchAdminUsersRequestObject) (api.SearchAdminUsersResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) ListAdminActions(context.Context, api.ListAdminActionsRequestObject) (api.ListAdminActionsResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UpdateAdminUser(context.Context, api.UpdateAdminUserRequestObject) (api.UpdateAdminUserResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) DeleteAdminUser(context.Context, api.DeleteAdminUserRequestObject) (api.DeleteAdminUserResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) BlockAdminUser(context.Context, api.BlockAdminUserRequestObject) (api.BlockAdminUserResponseObject, error) {
	return nil, errNotImplemented
}

func (unimplemented) UnblockAdminUser(context.Context, api.UnblockAdminUserRequestObject) (api.UnblockAdminUserResponseObject, error) {
	return nil, errNotImplemented
}
