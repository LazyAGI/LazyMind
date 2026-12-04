# Recovery policy v1

- Failed or interrupted Attempt: target that step alone; Runtime resolves retry.
- Changed succeeded result: target the earliest invalidated step; Runtime resolves
  rewind and downstream staleness.
- During dynamic adjustments, the coordinator may retain completed downstream
  attempts after validating their current inputs and unchanged contracts. Follow
  the returned projection: a reused result remains succeeded and is not a bypass
  or a fresh execution. Never use `skip_step` to express reuse or start downstream
  SubAgents to decide their own re-execution. Version details record reuse reasons.
- Stopped Session: resume only after explicit user or Host authorization.
- Version conflict or event gap: refresh the projection before deciding again.
- Unknown command outcome: reconcile by command id; never blindly replay.
- Missing Artifact: fail structurally and preserve the Attempt evidence.

Never edit projection state, choose an internal retry/rewind operation, or combine
recovery with fresh frontier work.
