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

extension FeedbackRequestsModel {
    /// True when `searchQuery` contains non-whitespace text.
    public var hasActiveSearchQuery: Bool {
        FeedbackSearch.isActive(searchQuery)
    }

    /// Clears the active client-side search query.
    public func clearSearch() {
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

    var activeDrivenSearchQuery: String? {
        switch searchMode {
        case .automatic:
            localSearchQuery
        case .disabled:
            nil
        case .external(let binding):
            binding.wrappedValue
        }
    }

    var builtInSearchBinding: Binding<String>? {
        guard case .automatic = searchMode else { return nil }
        return $localSearchQuery
    }

    var builtInSearchPresented: Binding<Bool>? {
        #if os(iOS)
        guard case .automatic = searchMode else { return nil }
        return $isSearchPresented
        #else
        return nil
        #endif
    }

    /// Clears FeedbackKit's search state when leaving the Feedback screen without mutating a host-owned binding.
    func clearScopedSearch() {
        if case .automatic = searchMode {
            localSearchQuery = ""
            #if os(iOS)
            isSearchPresented = false
            #endif
        }
        model.clearSearch()
    }

    /// Clears the active search query from an explicit user action (such as the "Clear search" button).
    func clearSearchFromUserAction() {
        switch searchMode {
        case .automatic:
            localSearchQuery = ""
            #if os(iOS)
            isSearchPresented = false
            #endif
        case .disabled:
            break
        case .external(let binding):
            binding.wrappedValue = ""
        }
        model.clearSearch()
    }
}

/// Conditionally attaches `.searchable` only when FeedbackKit owns the search field, using host-friendly placement
/// that stays scoped to the Feedback navigation stack or split sidebar.
struct FeedbackSearchModifier: ViewModifier {
    let text: Binding<String>?
    let isPresented: Binding<Bool>?
    let isStacked: Bool
    var isEmbeddedColumn = false

    @ViewBuilder
    func body(content: Content) -> some View {
        if let text {
            #if os(iOS)
            if let isPresented {
                content.searchable(
                    text: text,
                    isPresented: isPresented,
                    placement: isStacked ? .navigationBarDrawer(displayMode: .always) : .sidebar,
                    prompt: "Search feedback"
                )
            } else {
                content.searchable(
                    text: text,
                    placement: isStacked ? .navigationBarDrawer(displayMode: .always) : .sidebar,
                    prompt: "Search feedback"
                )
            }
            #else
            content.searchable(
                text: text,
                placement: .automatic,
                prompt: "Search feedback"
            )
            #endif
        } else {
            content
        }
    }
}
