import Foundation

/// Pre-normalized, `Sendable` search index built off the main actor so client-side feedback list filtering never
/// re-normalizes Feature Areas or runs repeated ICU scans on `@MainActor` per keystroke.
struct FeedbackSearchIndex: Sendable {
    /// Pre-folded representation of one searchable text field.
    ///
    /// When `isFastFoldSafe` is true, every grapheme cluster in `raw` maps bijectively to a self-synchronizing
    /// UTF-8 sequence in `foldedUTF8`, so UTF-8 byte containment (`memmem`) is mathematically identical to
    /// `raw.range(of: token, options: [.caseInsensitive, .diacriticInsensitive]) != nil` for any fast-fold-safe token.
    /// Strings containing expanding folds (such as `ß` -> `ss` or `ﬁ` -> `fi`), combining clusters, Hangul Jamo,
    /// or ZWJ sequences fall back to exact Foundation matching so results remain 100% identical to legacy matching.
    struct Field: Sendable {
        let raw: String
        let foldedUTF8: [UInt8]
        let isFastFoldSafe: Bool

        init(_ raw: String) {
            self.raw = raw
            let analysis = FeedbackSearchIndex.analyze(raw)
            foldedUTF8 = analysis.foldedUTF8
            isFastFoldSafe = analysis.isFastFoldSafe
        }

        func matches(_ token: PreparedToken) -> Bool {
            if isFastFoldSafe, token.isFastFoldSafe {
                return FeedbackSearchIndex.utf8Contains(foldedUTF8, token.foldedUTF8)
            }
            return raw.range(of: token.raw, options: [.caseInsensitive, .diacriticInsensitive]) != nil
        }
    }

    struct Entry: Sendable {
        let id: String
        let rawArea: String?
        let title: Field
        let area: Field?
        let initialMessage: Field?

        func matchesRawText(of thread: FeedbackThread) -> Bool {
            title.raw == thread.title
                && rawArea == thread.area
                && initialMessage?.raw == thread.initialMessage
        }
    }

    struct PreparedToken: Sendable {
        let raw: String
        let foldedUTF8: [UInt8]
        let isFastFoldSafe: Bool

        init(_ raw: Substring) {
            let text = String(raw)
            self.raw = text
            let analysis = FeedbackSearchIndex.analyze(text)
            foldedUTF8 = analysis.foldedUTF8
            isFastFoldSafe = analysis.isFastFoldSafe
        }
    }

    let revision: UInt64
    let entries: [Entry]

    static func build(
        from threads: [FeedbackThread],
        revision: UInt64,
        reusing previous: Self? = nil,
        checkCancellation: Bool = false
    ) throws -> Self {
        let previousByID: [String: Entry] = if let previous, !previous.entries.isEmpty {
            Dictionary(uniqueKeysWithValues: previous.entries.map { ($0.id, $0) })
        } else {
            [:]
        }
        var entries: [Entry] = []
        entries.reserveCapacity(threads.count)
        for (index, thread) in threads.enumerated() {
            if checkCancellation, index & 0x3F == 0 {
                try Task.checkCancellation()
            }
            if let reused = previousByID[thread.id], reused.matchesRawText(of: thread) {
                entries.append(reused)
                continue
            }
            let normalizedArea = FeedbackArea.normalized(thread.area) ?? thread.area
            entries.append(Entry(
                id: thread.id,
                rawArea: thread.area,
                title: Field(thread.title),
                area: normalizedArea.map(Field.init),
                initialMessage: thread.initialMessage.map(Field.init)
            ))
        }
        return Self(revision: revision, entries: entries)
    }

    static func prepareTokens(for rawQuery: String) -> [PreparedToken] {
        FeedbackSearch.normalizedQuery(rawQuery)
            .split(whereSeparator: \.isWhitespace)
            .map(PreparedToken.init)
    }

    /// Returns the IDs of all indexed entries matching `rawQuery` (or `nil` when the query is blank/inactive).
    func matchingIDs(for rawQuery: String, checkCancellation: Bool = true) throws -> Set<String>? {
        let tokens = Self.prepareTokens(for: rawQuery)
        guard !tokens.isEmpty else {
            return nil
        }
        var matches: Set<String> = []
        matches.reserveCapacity(min(entries.count, 64))
        for (index, entry) in entries.enumerated() {
            if checkCancellation, index & 0x3F == 0 {
                try Task.checkCancellation()
            }
            if Self.entryMatches(entry, tokens: tokens) {
                matches.insert(entry.id)
            }
        }
        return matches
    }

    private static func entryMatches(_ entry: Entry, tokens: [PreparedToken]) -> Bool {
        tokens.allSatisfy { token in
            if entry.title.matches(token) { return true }
            if let area = entry.area, area.matches(token) { return true }
            if let message = entry.initialMessage, message.matches(token) { return true }
            return false
        }
    }

    /// Analyzes a string once to produce pre-folded UTF-8 bytes when 1-to-1 grapheme folding is guaranteed exact.
    /// Scans ASCII bytes directly and only inspects Swift grapheme clusters around non-ASCII scalars.
    static func analyze(_ string: String) -> (foldedUTF8: [UInt8], isFastFoldSafe: Bool) {
        let utf8 = string.utf8
        var bytes: [UInt8] = []
        bytes.reserveCapacity(utf8.count)

        var index = utf8.startIndex
        let end = utf8.endIndex
        while index < end {
            let byte = utf8[index]
            if byte < 0x80 {
                let next = utf8.index(after: index)
                // If an ASCII base scalar is followed by a combining mark (non-ASCII UTF-8 lead byte), defer to the
                // grapheme cluster handler so `e` + U+0301 folds as one cluster (`"e"`).
                if next == end || utf8[next] < 0x80 {
                    bytes.append((byte >= 65 && byte <= 90) ? (byte + 32) : byte)
                    index = next
                    continue
                }
            }

            let charIndex = index.samePosition(in: string) ?? string.index(before: string.index(after: index))
            let character = string[charIndex]
            let nextCharIndex = string.index(after: charIndex)

            guard appendFoldedCharacter(character, into: &bytes) else {
                return ([], false)
            }
            index = nextCharIndex.samePosition(in: utf8) ?? end
        }
        return (bytes, true)
    }

    private static func appendFoldedCharacter(_ character: Character, into bytes: inout [UInt8]) -> Bool {
        if character.unicodeScalars.count == 1, let scalar = character.unicodeScalars.first {
            let value = scalar.value
            if value < 0x80 {
                let byte = UInt8(value)
                bytes.append((byte >= 65 && byte <= 90) ? (byte + 32) : byte)
                return true
            }
            // Common typography punctuation (em-dash, curly quotes, ellipsis, bullets) and CJK unified ideographs
            // are single-scalar and invariant under case+diacritic folding.
            if (value >= 0x2010 && value <= 0x206F) || (value >= 0x4E00 && value <= 0x9FFF) {
                let raw = String(scalar)
                if raw.folding(options: [.caseInsensitive, .diacriticInsensitive], locale: nil) == raw {
                    bytes.append(contentsOf: raw.utf8)
                    return true
                }
            }
        }
        let folded = String(character).folding(options: [.caseInsensitive, .diacriticInsensitive], locale: nil)
        let foldedUTF8 = folded.utf8
        if foldedUTF8.count == 1,
           let first = foldedUTF8.first,
           first < 0x80,
           character.unicodeScalars.first.map({ !CharacterSet.nonBaseCharacters.contains($0) }) == true {
            bytes.append(first)
            return true
        }
        return false
    }

    static func utf8Contains(_ haystack: [UInt8], _ needle: [UInt8]) -> Bool {
        guard !needle.isEmpty, haystack.count >= needle.count else {
            return false
        }
        return haystack.withUnsafeBufferPointer { haystackBuffer in
            needle.withUnsafeBufferPointer { needleBuffer in
                guard let haystackBase = haystackBuffer.baseAddress,
                      let needleBase = needleBuffer.baseAddress
                else {
                    return false
                }
                return memmem(haystackBase, haystackBuffer.count, needleBase, needleBuffer.count) != nil
            }
        }
    }
}

/// Immutable result of an off-main search execution against one thread-corpus revision.
struct FeedbackSearchResult: Sendable, Equatable {
    let revision: UInt64
    let normalizedQuery: String
    /// Matching feedback thread IDs, or `nil` when `normalizedQuery` is empty (all rows match).
    let matchingIDs: Set<String>?
}

/// Dedicated background actor owning the pre-normalized `FeedbackSearchIndex` so both index construction and
/// per-keystroke filtering execute strictly off `@MainActor` with cooperative cancellation.
actor FeedbackSearchEngine {
    typealias BeforeFilterHook = @Sendable (String) async throws -> Void

    private var cachedIndex: FeedbackSearchIndex?
    private let beforeFilter: BeforeFilterHook?

    init(beforeFilter: BeforeFilterHook? = nil) {
        self.beforeFilter = beforeFilter
    }

    /// Builds and caches the pre-normalized search index off `@MainActor` for `revision`, reusing unchanged entries
    /// from the prior revision so single-thread status or metadata updates do not re-fold the entire corpus.
    @discardableResult
    func warmIndex(threads: [FeedbackThread], revision: UInt64) throws -> FeedbackSearchIndex {
        if let cachedIndex, cachedIndex.revision == revision {
            return cachedIndex
        }
        let built = try FeedbackSearchIndex.build(
            from: threads,
            revision: revision,
            reusing: cachedIndex,
            checkCancellation: true
        )
        cachedIndex = built
        return built
    }

    /// Filters `threads` against `rawQuery` off `@MainActor`, reusing the cached pre-normalized index when `revision`
    /// matches and cooperatively honouring task cancellation before and during matching.
    func search(
        query rawQuery: String,
        threads: [FeedbackThread],
        revision: UInt64
    ) async throws -> FeedbackSearchResult {
        try Task.checkCancellation()
        let normalized = FeedbackSearch.normalizedQuery(rawQuery)
        let index = try warmIndex(threads: threads, revision: revision)
        if let beforeFilter {
            try await beforeFilter(normalized)
        }
        try Task.checkCancellation()
        let matches = try index.matchingIDs(for: normalized, checkCancellation: true)
        try Task.checkCancellation()
        return FeedbackSearchResult(revision: revision, normalizedQuery: normalized, matchingIDs: matches)
    }
}
