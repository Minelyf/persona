---- MODULE PermConfirmU1 ----
(* Bounded TLA+ model of the permconfirm U1 invariant (docs/review/ux-invariants.md):
   "What you see is what you approve."

   The model covers the bounded core state machine of server/internal/assistant/task/permconfirm:

   * Plan confirmation: a fresh preview carries revision `rev`; the owner sees it
     (`viewedRev`), submits a review that names a revision (`submittedRev`), and
     ConfirmPlanTasks applies it (`keptRev`, `keptConfirm`) before the start guard
     validates it (`started`). A stale, missing, unknown or mismatched revision,
     an unconfirmed unverified row and an unsupported row are refused without
     changing the applied state (SubmitRefused / StartRefused).
   * Owner decision grant: BuildExecutionOffer derives `offerRev`; an owner card
     press verifies the revision and mode and records one grant (`records`,
     `grantRev`, `grantMode`, `grantByDefault`); a replayed answer never records a
     second grant and never replays a different mode; a continuation start checks
     the recorded grant against the current revision (`grantStarted`).
   * Read-only role continuation: a read-only collaboration role completes
     (`roleCap = "readonly"`, `readonlyDone = TRUE`), the execution offer
     pre-resolves a writable target role and isolated workspace (`targetRole`,
     `targetWs`), the owner confirms and records that target (`grantRole`,
     `grantWs`), and the continuation starts exactly on the approved target
     (`startRole`, `startWs`). StrictPreResolve = FALSE models the old deadlock
     where the offer pinned the read-only role and old workspace.

   StrictRev = TRUE models the current Go guards. StrictRev = FALSE is the
   ablation that switches the revision checks off and must be caught by TLC.
   StrictPreResolve = TRUE models pre-resolution of a writable target and
   isolated workspace for a read-only role. StrictPreResolve = FALSE must be
   caught by AllSafe and by the liveness gate.

   Revisions are abstracted to 1 (first fresh preview) and 2 (after Drift).
   Submitted revisions add 0 (missing) and 3 (unknown or mismatched). There is no
   unbounded counter: `records` can only grow from 0 to 1 under the guards. *)

EXTENDS Naturals, TLC

CONSTANTS StrictRev, StrictPreResolve

SubRevs  == 0..3
Revs     == 1..2
KeptRevs == 0..2
Modes    == {"default", "bypass"}
RoleCaps == {"readonly", "writable"}
Workspaces == {"existing", "isolated"}

VARIABLES
  rev,                (* current fresh preview revision: 1..2 *)
  reason,             (* "" | "unverified" | "unsupported" *)
  viewedRev,          (* revision the owner was shown: 0..2 *)
  submittedRev,       (* revision in the owner's submitted review: 0..3 *)
  submittedConfirm,   (* the owner confirmed the unverified row *)
  applyRev,           (* fresh revision observed when the review was applied: 0..2 *)
  keptRev,            (* revision applied to the task: 0..2 *)
  keptConfirm,        (* the applied row is owner_confirmed *)
  started,            (* the task started from the applied confirmation *)
  offerRev,           (* current execution-offer revision: 0..2 *)
  records,            (* recorded execution decisions: 0..1 *)
  grantRev,           (* revision recorded on the decision grant: 0..2 *)
  recordedAtRev,      (* fresh revision when the decision was recorded: 0..2 *)
  grantMode,          (* recorded execution mode: "" | "default" | "bypass" *)
  grantByDefault,     (* the recorded grant was taken by default (must be FALSE) *)
  grantStarted,       (* a continuation started from the recorded grant *)
  roleCap,            (* origin role capability: "readonly" | "writable" *)
  workspace,          (* origin workspace isolation: "existing" | "isolated" *)
  readonlyDone,       (* the read-only role completed its work *)
  targetRole,         (* pre-resolved offer target role: "" | "readonly" | "writable" *)
  targetWs,           (* pre-resolved offer target workspace: "" | "existing" | "isolated" *)
  grantRole,          (* recorded grant target role: "" | "readonly" | "writable" *)
  grantWs,            (* recorded grant target workspace: "" | "existing" | "isolated" *)
  startRole,          (* continuation start role: "" | "readonly" | "writable" *)
  startWs             (* continuation start workspace: "" | "existing" | "isolated" *)

vars == <<rev, reason, viewedRev, submittedRev, submittedConfirm,
          applyRev, keptRev, keptConfirm, started,
          offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
          roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

Init ==
  /\ rev = 1
  /\ reason \in {"", "unverified", "unsupported"}
  /\ viewedRev = 0
  /\ submittedRev = 0
  /\ submittedConfirm = FALSE
  /\ applyRev = 0
  /\ keptRev = 0
  /\ keptConfirm = FALSE
  /\ started = FALSE
  /\ offerRev = 0
  /\ records = 0
  /\ grantRev = 0
  /\ recordedAtRev = 0
  /\ grantMode = ""
  /\ grantByDefault = FALSE
  /\ grantStarted = FALSE
  /\ roleCap \in RoleCaps
  /\ workspace \in Workspaces
  /\ (roleCap = "readonly" => workspace = "existing")
  /\ readonlyDone = FALSE
  /\ targetRole = ""
  /\ targetWs = ""
  /\ grantRole = ""
  /\ grantWs = ""
  /\ startRole = ""
  /\ startWs = ""

(* The normal gate models the happy path of a ready row. *)
InitHappy == Init /\ reason = ""

(* The read-only liveness gate starts with a completed read-only role and a ready row. *)
InitReadonly == Init /\ roleCap = "readonly" /\ workspace = "existing" /\ reason = ""

(* Revision gates bypassed by the ablation StrictRev = FALSE. *)
ApplyRevisionOK == IF StrictRev THEN submittedRev = rev ELSE TRUE
StartRevisionOK == IF StrictRev THEN keptRev = rev ELSE TRUE
GrantStartRevisionOK == IF StrictRev THEN grantRev = rev ELSE TRUE

StartRowOK == reason # "unverified" \/ keptConfirm

(* ===========================================================================
   Plan confirmation (BuildPlanReview -> CheckConfirmedReview ->
   ConfirmPlanTasks -> CheckStartPreconditions -> ValidateTaskPermissionStart)
   =========================================================================== *)

Preview ==
  /\ viewedRev # rev
  /\ viewedRev' = rev
  /\ UNCHANGED <<rev, reason, submittedRev, submittedConfirm, applyRev, keptRev, keptConfirm, started,
                 offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

(* The target or settings moved: the fresh preview revision advances to 2 and
   an existing offer revision advances with it. *)
Drift ==
  /\ rev = 1
  /\ started = FALSE
  /\ grantStarted = FALSE
  /\ rev' = 2
  /\ offerRev' = IF offerRev = 0 THEN 0 ELSE 2
  /\ UNCHANGED <<reason, viewedRev, submittedRev, submittedConfirm, applyRev, keptRev, keptConfirm, started,
                 records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

SubmitAccepted(s, c) ==
  /\ s \in SubRevs /\ c \in {TRUE, FALSE}
  /\ s = rev
  /\ \/ reason = ""
     \/ reason = "unverified" /\ c
  /\ started = FALSE
  /\ submittedRev' = s
  /\ submittedConfirm' = (reason = "unverified" /\ c)
  /\ UNCHANGED <<rev, reason, viewedRev, applyRev, keptRev, keptConfirm, started,
                 offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

SubmitRefused(s, c) ==
  /\ s \in SubRevs /\ c \in {TRUE, FALSE}
  /\ \/ s # rev
     \/ reason = "unsupported"
     \/ reason = "unverified" /\ ~c
  /\ started = FALSE
  /\ submittedRev' = s
  /\ submittedConfirm' = IF reason = "unverified" THEN c ELSE FALSE
  /\ UNCHANGED <<rev, reason, viewedRev, applyRev, keptRev, keptConfirm, started,
                 offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

Apply ==
  /\ started = FALSE
  /\ ApplyRevisionOK
  /\ \/ reason = ""
     \/ reason = "unverified" /\ submittedConfirm
  /\ keptRev' = submittedRev
  /\ applyRev' = rev
  /\ keptConfirm' = (reason = "unverified" /\ submittedConfirm)
  /\ UNCHANGED <<rev, reason, viewedRev, submittedRev, submittedConfirm, started,
                 offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

StartPass ==
  /\ started = FALSE
  /\ keptRev # 0
  /\ StartRevisionOK
  /\ StartRowOK
  /\ started' = TRUE
  /\ UNCHANGED <<rev, reason, viewedRev, submittedRev, submittedConfirm, applyRev, keptRev, keptConfirm,
                 offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

StartRefused ==
  /\ started = FALSE
  /\ ~(keptRev # 0 /\ StartRevisionOK /\ StartRowOK)
  /\ UNCHANGED vars

(* ===========================================================================
   Owner decision grant (BuildExecutionOffer -> CheckExecutionMode ->
   ApplyDecisionProvenance -> CheckReplayExecutionMode -> ValidateExecutionGrant)
   =========================================================================== *)

(* A read-only role completed its work; only then may its execution offer be
   generated with a pre-resolved writable target and isolated workspace. *)
ReadonlyComplete ==
  /\ roleCap = "readonly"
  /\ readonlyDone = FALSE
  /\ started = TRUE
  /\ readonlyDone' = TRUE
  /\ UNCHANGED <<rev, reason, viewedRev, submittedRev, submittedConfirm, applyRev, keptRev, keptConfirm, started,
                 offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, targetRole, targetWs, grantRole, grantWs, startRole, startWs>>

Offer ==
  /\ offerRev = 0
  /\ grantStarted = FALSE
  /\ (roleCap # "readonly" \/ readonlyDone)
  /\ offerRev' = rev
  /\ targetRole' = IF (roleCap = "readonly" /\ ~StrictPreResolve) THEN roleCap ELSE "writable"
  /\ targetWs' = IF (roleCap = "readonly" /\ StrictPreResolve) THEN "isolated" ELSE workspace
  /\ UNCHANGED <<rev, reason, viewedRev, submittedRev, submittedConfirm, applyRev, keptRev, keptConfirm, started,
                 records, grantRev, recordedAtRev, grantMode, grantByDefault, grantStarted,
                 roleCap, workspace, readonlyDone, grantRole, grantWs, startRole, startWs>>

(* An answer whose revision is unknown, missing or stale is refused without
   recording anything. *)
AnswerStale(s) ==
  /\ s \in SubRevs
  /\ offerRev # 0
  /\ ~(s = offerRev /\ offerRev = rev)
  /\ records = 0
  /\ grantStarted = FALSE
  /\ UNCHANGED vars

(* An answer taken by default (never the owner's own press) is refused. *)
AnswerDefault ==
  /\ offerRev # 0
  /\ records = 0
  /\ grantStarted = FALSE
  /\ UNCHANGED vars

(* An answer on an option that does not grant execution, or in a mode the offer
   does not allow, is refused. *)
AnswerInvalid ==
  /\ offerRev # 0
  /\ records = 0
  /\ grantStarted = FALSE
  /\ UNCHANGED vars

(* The owner's press verifies the displayed revision and mode and records the
   one decision grant, including the pre-resolved target role and workspace. *)
RecordGrant(s, m, d) ==
  /\ s \in SubRevs /\ m \in Modes /\ d \in {TRUE, FALSE}
  /\ reason = ""
  /\ offerRev # 0
  /\ s = offerRev /\ offerRev = rev
  /\ records = 0
  /\ d = FALSE
  /\ grantStarted = FALSE
  /\ targetRole # "" /\ targetWs # ""
  /\ records' = records + 1
  /\ grantRev' = s
  /\ recordedAtRev' = rev
  /\ grantMode' = m
  /\ grantByDefault' = d
  /\ grantRole' = targetRole
  /\ grantWs' = targetWs
  /\ UNCHANGED <<rev, reason, viewedRev, submittedRev, submittedConfirm, applyRev, keptRev, keptConfirm, started,
                 offerRev, grantStarted, roleCap, workspace, readonlyDone, targetRole, targetWs, startRole, startWs>>

(* Replaying the recorded answer with the same mode is idempotent: no second
   grant is recorded. *)
ReplaySame(m) ==
  /\ m \in Modes
  /\ records = 1
  /\ m = grantMode
  /\ grantStarted = FALSE
  /\ UNCHANGED vars

(* Replaying the recorded answer with another mode is refused. *)
ReplayMismatch(m) ==
  /\ m \in Modes
  /\ records = 1
  /\ m # grantMode
  /\ grantStarted = FALSE
  /\ UNCHANGED vars

GrantStartPass ==
  /\ grantStarted = FALSE
  /\ records = 1
  /\ GrantStartRevisionOK
  /\ grantByDefault = FALSE
  /\ grantMode # ""
  /\ grantRole = "writable"
  /\ grantWs # ""
  /\ (roleCap # "readonly" \/ grantWs = "isolated")
  /\ startRole' = grantRole
  /\ startWs' = grantWs
  /\ grantStarted' = TRUE
  /\ UNCHANGED <<rev, reason, viewedRev, submittedRev, submittedConfirm, applyRev, keptRev, keptConfirm, started,
                 offerRev, records, grantRev, recordedAtRev, grantMode, grantByDefault,
                 roleCap, workspace, readonlyDone, targetRole, targetWs, grantRole, grantWs>>

GrantStartRefused ==
  /\ grantStarted = FALSE
  /\ ~(records = 1 /\ GrantStartRevisionOK /\ grantByDefault = FALSE /\ grantMode # ""
       /\ grantRole = "writable" /\ grantWs # "" /\ (roleCap # "readonly" \/ grantWs = "isolated"))
  /\ UNCHANGED vars

(* Both lifecycles finished: a real exit so the deadlock gate reports no
   unintended terminal. *)
Finish ==
  /\ started = TRUE
  /\ grantStarted = TRUE
  /\ UNCHANGED vars

NormalNext ==
  \/ Preview
  \/ (\E s \in SubRevs : \E c \in {TRUE, FALSE} : SubmitAccepted(s, c))
  \/ Apply
  \/ StartPass
  \/ ReadonlyComplete
  \/ Offer
  \/ (\E s \in SubRevs : \E m \in Modes : \E d \in {TRUE, FALSE} : RecordGrant(s, m, d))
  \/ (\E m \in Modes : ReplaySame(m))
  \/ GrantStartPass
  \/ Finish

FaultNext ==
  \/ Drift
  \/ (\E s \in SubRevs : \E c \in {TRUE, FALSE} : SubmitRefused(s, c))
  \/ StartRefused
  \/ (\E s \in SubRevs : AnswerStale(s))
  \/ AnswerDefault
  \/ AnswerInvalid
  \/ (\E m \in Modes : ReplayMismatch(m))
  \/ GrantStartRefused

Next == NormalNext \/ FaultNext

Spec == Init /\ [][Next]_vars

(* Liveness gate for the read-only continuation path: once the read-only role
   completed and the owner recorded the grant, the continuation must start. *)
SpecLive == InitReadonly /\ [][NormalNext]_vars /\ WF_vars(GrantStartPass)
ReadonlyGrantLiveness == (roleCap = "readonly" /\ readonlyDone /\ records = 1) ~> grantStarted

(* ===========================================================================
   U1 safety invariants
   =========================================================================== *)

(* What was applied equals what the review approved: ConfirmPlanTasks only
   applies the revision that was current when the owner's review was checked. *)
I1_AppliedMatchesApproved ==
  keptRev # 0 => keptRev = applyRev

(* A started task matches the current preview revision and its confirmation:
   the start guard refuses a missing or stale revision. *)
I2_StartedMatchesCurrentPreview ==
  started =>
    /\ keptRev # 0
    /\ keptRev = rev
    /\ keptConfirm = (reason = "unverified")

(* An unverified row is applied only after the owner's explicit confirmation. *)
I3_ConfirmedUnverifiedApplied ==
  (keptRev # 0 /\ reason = "unverified") => keptConfirm

(* A row blocked as unsupported is never applied. *)
I4_NoUnsupportedApplied ==
  keptRev # 0 => reason # "unsupported"

(* A single decision is recorded once. *)
I5_SingleDecisionRecorded ==
  records <= 1

(* The recorded grant carries the revision and mode that were current at the
   owner's press, and was never taken by default. *)
I6_GrantRecordedAtRevision ==
  records >= 1 =>
    /\ grantRev # 0
    /\ grantRev = recordedAtRev
    /\ grantMode # ""
    /\ grantByDefault = FALSE

(* A continuation starts only from a recorded grant matching the current
   revision and never by default. *)
I7_GrantStartMatchesRecorded ==
  grantStarted =>
    /\ records >= 1
    /\ grantRev = rev
    /\ grantMode # ""
    /\ grantByDefault = FALSE

(* A read-only role never writes without an approved writable grant, and its
   continuation starts only on the approved writable role and isolated workspace. *)
I8_ReadonlyRoleStartsApprovedWritableTarget ==
  /\ (grantStarted \/ startRole # "" \/ startWs # "") =>
       /\ grantStarted
       /\ records >= 1
       /\ startRole = "writable"
       /\ startRole = grantRole
       /\ startWs = grantWs
       /\ (roleCap = "readonly" => grantWs = "isolated")

(* An execution offer generated for a read-only role pre-resolves a writable
   target role and an isolated workspace before the owner sees it. *)
I9_ReadonlyOfferPreResolvesTarget ==
  (roleCap = "readonly" /\ offerRev # 0) =>
    /\ targetRole = "writable"
    /\ targetWs = "isolated"

(* A recorded grant keeps the pre-resolved offer target; the continuation never
   widens beyond what the owner approved. *)
I10_GrantMatchesPreResolvedTarget ==
  records >= 1 =>
    /\ targetRole # ""
    /\ targetWs # ""
    /\ grantRole = targetRole
    /\ grantWs = targetWs

AllSafe ==
  /\ I1_AppliedMatchesApproved
  /\ I2_StartedMatchesCurrentPreview
  /\ I3_ConfirmedUnverifiedApplied
  /\ I4_NoUnsupportedApplied
  /\ I5_SingleDecisionRecorded
  /\ I6_GrantRecordedAtRevision
  /\ I7_GrantStartMatchesRecorded
  /\ I8_ReadonlyRoleStartsApprovedWritableTarget
  /\ I9_ReadonlyOfferPreResolvesTarget
  /\ I10_GrantMatchesPreResolvedTarget

(* ===========================================================================
   Reachability probes (each is the negation of a target state, so TLC's
   counterexample is the witness the independent graph check replays)
   =========================================================================== *)

ProbeReadyStarted        == ~(started = TRUE /\ reason = "" /\ keptRev = 1)
ProbeConfirmedStarted    == ~(started = TRUE /\ reason = "unverified" /\ keptConfirm = TRUE)
ProbeUnknownRefusal      == ~(submittedRev = 3)
ProbeDriftedRecovered    == ~(started = TRUE /\ keptRev = 2)
ProbeRecordedGrant       == ~(records = 1 /\ grantRev = 1 /\ grantMode = "default")
ProbeStaleGrantAfterDrift == ~(records = 1 /\ rev = 2 /\ grantRev = 1)
ProbeGrantStarted        == ~(grantStarted = TRUE /\ grantRev = 1)
ProbeReadonlyOfferPreResolved == ~(roleCap = "readonly" /\ readonlyDone = TRUE /\ offerRev = 1 /\ targetRole = "writable" /\ targetWs = "isolated")
ProbeReadonlyGrantStarted == ~(roleCap = "readonly" /\ grantStarted = TRUE /\ grantRole = "writable" /\ grantWs = "isolated" /\ startRole = "writable" /\ startWs = "isolated")

====
