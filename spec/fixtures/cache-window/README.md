# Chat cache window

`tails.json` (version 1) contains invented, ordered **cache** items, not strict transport payloads. Start each
case with `has_more: false`. Compare every retained ID in order and the resulting `has_more`: discarding a prefix
must keep backward paging available. The expectations were derived by hand, not captured from Rust.

- `apple/Shared/ChatCache.swift`, `tail(_:turns:)` with two turns: count user text except queued, wake and
  `Injected.of` messages, then back up over the whole first sequence. See `ChatStoreTests.cacheTailKeepsWholeLines`
  and `MainConversationHistoryTests.supervisionAndCompactionNeverEvictRealUserQuestions`.
- `apple/Shared/Injected.swift` and `MessageSource.swift`: app/peer text protects an unmarked template, and a
  user message-source block also overrides a mark. The literal prompt text is protocol data.
- `SubagentDeliveryTests.cacheTailsRetainReferencedLaunchExchangesAndUnrelatedPeersStayMessages` and
  `ChatTranscriptTypes.swift` (`isUserInput`): follow retained agent reports back to the most recent eligible
  input before the Agent or Task call. Prefer the item's call ID to the task's. Scan newly included reports too;
  a user image can start the exchange, but a tool image cannot.

Rust replays the window directly; Kotlin/JNI and the ArkTS host replay every case by saving a verified latest
page and opening the stored chat again. The independent C client checks the storage protocol separately. Large
inputs and repeated keys are constructed in tests rather than passed through a normalizing fixture parser.
The 6 MiB rule follows the approved phase 4 design (drop images once, no second text cut); current Apple `save`
also trims oversized text. This is source-derived evidence, not an Apple runtime replay or a production switch.
