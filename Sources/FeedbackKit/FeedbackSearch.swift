import Foundation
import SwiftUI

/// Controls how `FeedbackRequestsView` renders or receives list search queries so host apps embedding Feedback
/// inside their own navigation or split-view layouts never display duplicate search fields.
public enum FeedbackSearchMode {
    /// Presents FeedbackKit's built-in `.searchable` field scoped to the Feedback list using platform-native placement
    /// (`.navigationBarDrawer(displayMode: .always)` in stacked iOS navigation, `.sidebar` in iPadOS split view, and
    /// `.automatic` on macOS so nested host sidebars never overlap).
    case automatic
    /// Disables FeedbackKit's built-in search field while still allowing programmatic filtering via
    /// `FeedbackRequestsModel.searchQuery`.
    case disabled
    /// Suppresses FeedbackKit's built-in search field and drives list filtering from a host-owned query binding.
    /// Clearing search from the no-results view writes `""` back to the binding; leaving the Feedback screen clears
    /// FeedbackKit's internal query without mutating the host binding.
    case external(Binding<String>)
}

/// Pure, instant client-side matching for `FeedbackThread` rows by title, Feature Area, or initial message preview.
enum FeedbackSearch {
    /// Trims surrounding whitespace and newlines from a raw search query.
    static func normalizedQuery(_ raw: String) -> String {
        raw.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// True when `raw` contains at least one non-whitespace character.
    static func isActive(_ raw: String) -> Bool {
        !normalizedQuery(raw).isEmpty
    }

    /// Case- and diacritic-insensitive match against a thread's title, normalized Feature Area, or message preview.
    /// Multi-word queries require every whitespace-separated token to match at least one searchable field.
    static func matches(_ thread: FeedbackThread, query: String) -> Bool {
        let tokens = normalizedQuery(query).split(whereSeparator: \.isWhitespace)
        guard !tokens.isEmpty else {
            return true
        }
        let fields = [
            thread.title,
            FeedbackArea.normalized(thread.area) ?? thread.area,
            thread.initialMessage,
        ].compactMap { $0 }
        return tokens.allSatisfy { token in
            fields.contains { field in
                field.range(of: token, options: [.caseInsensitive, .diacriticInsensitive]) != nil
            }
        }
    }
}

/// Lightweight `@MainActor` counters used by deterministic counting and performance tests to verify zero synchronous
/// main-actor search index rebuilds, zero wasted area-group builds, and debounced interactive commits.
struct FeedbackSearchDiagnostics: Equatable, Sendable {
    var syncMainActorIndexBuilds = 0
    var syncMainActorQueryScans = 0
    var areaGroupBuilds = 0
    var interactiveSearchCommits = 0
}

/// Mutable `@MainActor` search scheduling and cache storage owned by `FeedbackRequestsModel`.
@MainActor
struct FeedbackSearchState {
    var corpusRevision: UInt64 = 1
    let engine: FeedbackSearchEngine
    var generation: UInt64 = 0
    var activeTask: Task<Void, Never>?
    var indexWarmTask: Task<Void, Never>?
    var pendingInteractiveQuery: String?
    var isCommittingResult = false
    var committedResult: FeedbackSearchResult?
    var prewarmedCorpusRevision: UInt64?
    var fallbackSyncIndex: FeedbackSearchIndex?
    var corpusCache: FeedbackListCorpusCache?
    var queryCache: FeedbackListQueryCache?
    var diagnostics = FeedbackSearchDiagnostics()

    init(engine: FeedbackSearchEngine = FeedbackSearchEngine()) {
        self.engine = engine
    }
}

extension FeedbackRequestsModel {
    /// Default interactive typing debounce for production models so rapid keystrokes coalesce before diffing the list.
    static let defaultInteractiveSearchDebounce: Duration = .milliseconds(120)

    /// True when `searchQuery` contains non-whitespace text.
    public var hasActiveSearchQuery: Bool {
        FeedbackSearch.isActive(searchQuery)
    }

    /// Clears the active client-side search query.
    public func clearSearch() {
        searchClearRevision &+= 1
        scheduleInteractiveSearch("")
    }

    func handleSearchQueryChange(from oldValue: String) {
        guard !searchState.isCommittingResult else {
            return
        }
        searchState.activeTask?.cancel()
        searchState.activeTask = nil
        searchState.generation &+= 1
        searchState.pendingInteractiveQuery = nil
        if FeedbackSearch.normalizedQuery(searchQuery) != searchState.committedResult?.normalizedQuery {
            searchState.committedResult = nil
        }
        invalidateQueryCache()
        if FeedbackSearch.normalizedQuery(searchQuery) != FeedbackSearch.normalizedQuery(oldValue) {
            applyPendingListOrder()
        }
    }
}

extension FeedbackRequestsView {
    /// Configures built-in or host-driven search for the feedback list.
    ///
    /// By default (`.automatic`), `FeedbackRequestsView` attaches a native `.searchable` field scoped to the Feedback
    /// screen and clears its query when leaving the screen. Host apps that provide their own per-section or window
    /// search field can pass `.disabled` to hide the built-in search field, or `.external($query)` to drive filtering
    /// from the host's search field without rendering two search boxes.
    public func search(_ mode: FeedbackSearchMode) -> Self {
        var view = self
        view.searchMode = mode
        return view
    }

    /// Clears FeedbackKit's search state when leaving the Feedback screen without mutating a host-owned binding.
    func clearScopedSearch() {
        searchResetRevision &+= 1
        model.clearSearch()
    }
}

/// Conditionally attaches `.searchable` and owns the built-in search text `@State` directly around the list column so
/// typing keystrokes never invalidate the outer `FeedbackRequestsView`, open `FeedbackChatView`, or `FeedbackListView`
/// body before a debounced search commits.
struct FeedbackSearchModifier: ViewModifier {
    let model: FeedbackRequestsModel
    let mode: FeedbackSearchMode
    let isStacked: Bool
    var isEmbeddedColumn = false
    var resetRevision = 0
    @State private var localSearchQuery = ""
    #if os(iOS)
    @State private var isSearchPresented = false
    #endif

    private var activeQuery: String? {
        switch mode {
        case .automatic:
            localSearchQuery
        case .disabled:
            nil
        case .external(let binding):
            binding.wrappedValue
        }
    }

    @ViewBuilder
    func body(content: Content) -> some View {
        searchableContent(content)
            .onChange(of: activeQuery, initial: true) { _, next in
                if let next {
                    model.scheduleInteractiveSearch(next)
                }
            }
            .onChange(of: ObjectIdentifier(model)) { _, _ in
                if let next = activeQuery {
                    model.scheduleInteractiveSearch(next)
                }
            }
            .onChange(of: resetRevision) { _, _ in
                resetLocalField()
            }
            .onChange(of: model.searchClearRevision) { _, _ in
                resetLocalField()
            }
    }

    @ViewBuilder
    private func searchableContent(_ content: Content) -> some View {
        if case .automatic = mode {
            #if os(iOS)
            content.searchable(
                text: $localSearchQuery,
                isPresented: $isSearchPresented,
                placement: isStacked ? .navigationBarDrawer(displayMode: .always) : .sidebar,
                prompt: "Search feedback"
            )
            #else
            content.searchable(
                text: $localSearchQuery,
                placement: .automatic,
                prompt: "Search feedback"
            )
            #endif
        } else {
            content
        }
    }

    private func resetLocalField() {
        guard case .automatic = mode else { return }
        localSearchQuery = ""
        #if os(iOS)
        isSearchPresented = false
        #endif
    }
}
