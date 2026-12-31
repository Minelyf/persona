package persona.core.domain.models

import persona.core.contracts.BackgroundTask
import persona.core.contracts.Session

/**
 * [this] row with what a summary row leaves out taken from [old], the same session's row held before (iOS
 * `preservingDetails`; docs/protocol/protocol.md "Summary rows"): a summary (one with `waiting`) carries the list's
 * fields and a Persona chat's `model_pick`, but not the launcher, the permission mode, the compaction, the waiting
 * launcher switch, the queued `pending_model` and the other chat-only details. Without them the model pill would read
 * "Following the default" while the hub runs the chat's own pick on its launcher, or lose a model picked while it works.
 * A complete row, or no row held, is taken as it is; what the summary does carry (the model, the effort, `model_pick`,
 * a new `pending_model`) is the summary's. Background tasks the summary's counts say have ended go
 * ([summaryPrunedBackground]).
 */
fun Session.keepingDetails(old: Session?): Session {
    if (waiting == null || old == null || old.unlisted || old.key != key) return this
    return copy(
        launcher = launcher ?: old.launcher,
        requestedModel = requestedModel ?: old.requestedModel,
        permissionMode = permissionMode ?: old.permissionMode,
        bypassAvailable = if (permissionMode == null) old.bypassAvailable else bypassAvailable,
        effort = effort ?: old.effort,
        efforts = efforts.ifEmpty { old.efforts },
        serviceTier = serviceTier ?: old.serviceTier,
        serviceTiers = serviceTiers.ifEmpty { old.serviceTiers },
        ultracode = ultracode ?: old.ultracode,
        background = background ?: summaryPrunedBackground(old.background),
        subagents = subagents ?: old.subagents,
        workflows = workflows ?: old.workflows,
        queued = queued ?: old.queued,
        queuedRelayed = if (queued == null) old.queuedRelayed else queuedRelayed,
        withdrawnQueuedIds = withdrawnQueuedIds ?: old.withdrawnQueuedIds,
        ports = ports ?: old.ports,
        suggestion = suggestion ?: old.suggestion,
        suggestionRisky = if (suggestion == null) old.suggestionRisky else suggestionRisky,
        codexRoute = codexRoute ?: old.codexRoute,
        codexRouteNote = codexRouteNote ?: old.codexRouteNote,
        runtime = runtime ?: old.runtime,
        runtimeFallback = runtimeFallback ?: old.runtimeFallback,
        modelFallback = modelFallback ?: old.modelFallback,
        modelRestore = modelRestore ?: old.modelRestore,
        compaction = compaction ?: old.compaction,
        asks = asks ?: old.asks,
        pendingSwitch = pendingSwitch ?: old.pendingSwitch,
        pendingModel = pendingModel ?: old.pendingModel,
        // Summary rows omit the coded start details. Keep the pair only while the failure they explain is unchanged;
        // a row carrying a new code must never inherit the previous code's arguments.
        startErrorCode = startErrorCode ?: old.startErrorCode.takeIf { startError == old.startError },
        startErrorArgs = if (startErrorCode != null) startErrorArgs else old.startErrorArgs.takeIf { startError == old.startError },
        undelivered = undelivered ?: old.undelivered,
        tags = tags ?: old.tags,
        channels = channels.ifEmpty { old.channels },
        guest = guest || old.guest,
    )
}

/**
 * The [background] tasks a row held before listed, as summary row [this]'s counts leave them (#33727; iOS
 * `summaryPrunedBackground`, the web's `pruneSummaryBackground`). When the counts say no blocking task runs any more,
 * the blocking entries have ended and would pin a stale background wait; services ([BackgroundTask.daemon]) stay.
 * With no running background command left, only the delegated agents and workflows its other counts still cover stay.
 * Other counts, or a complete row, keep the list as it was.
 */
fun Session.summaryPrunedBackground(background: List<BackgroundTask>?): List<BackgroundTask>? {
    if (waiting == null || background.isNullOrEmpty()) return background
    val noBlockingTasks = (backgroundCountHint ?: 0) == 0 && backgroundWorking != true && !backgroundWaiting
    val kept = when {
        backgroundTasksCount == 0 && noBlockingTasks -> background.filter { !it.isBlocking }
        backgroundTasksCount == 0 -> background.filter { !it.isBlocking || it.isWorkflow || it.isAgent }
        backgroundCountHint == 0 && noBlockingTasks -> background.filter { !it.isBlocking }
        else -> return background
    }
    return kept.ifEmpty { null }
}
