import Foundation
import SwiftUI

/// Pure, explicit state table governing Feedback conversation selection and split-view column visibility across
/// compact (single-column phone / folded foldable) and regular (unfolded foldable / tablet / desktop) layouts.
///
/// Platform convention enforced for size-class transitions:
/// - **Compact launch / appear / list refresh**: never auto-pushes into a chat; lands on the list.
/// - **Regular launch / appear / list refresh**: sidebar is visible by default (`.all`). Restores the per-app saved
///   chat ID if present in the list; otherwise selects the most recent chat shown, whichever section it is in, else the
///   Coordinator chat when no user chats exist, else `nil` (empty state) when the list is empty.
/// - **Unfold (`compact -> regular`)**: when nothing is selected on compact, restores saved ID or falls back per above
///   with `.all` visibility (sidebar visible). When the user explicitly opened a chat on compact, keeps it open.
/// - **Fold (`regular -> compact`)**: clears an automatically restored or fallback selection back to `nil` (list) so
///   folding never traps the user in a detail screen they did not open, while preserving a user-opened chat or draft.
enum FeedbackSelectionPolicy {
    enum LayoutClass: Equatable, Hashable, Sendable {
        case compact
        case regular
    }

    enum SplitPresentation: Equatable, Hashable, Sendable {
        case beside
        case overlay
    }

    enum SelectionOrigin: Equatable, Hashable, Sendable {
        case none
        /// Restored from persistence or auto-selected as the regular-width fallback.
        case automatic
        /// Explicitly opened by the user (row tap, New feedback, or notification/link request).
        case user
    }

    enum ColumnVisibility: Equatable, Hashable, Sendable {
        case all
        case detailOnly

        var splitVisibility: NavigationSplitViewVisibility {
            switch self {
            case .all: .all
            case .detailOnly: .detailOnly
            }
        }

        init(_ visibility: NavigationSplitViewVisibility) {
            self = visibility == .detailOnly ? .detailOnly : .all
        }
    }

    /// Projection of the live feedback list, composed with `FeedbackListPresentation` ordering/pinning, collapsible
    /// Feature Area sections, active filters, and scoped search.
    struct ListSnapshot: Equatable, Sendable {
        var displayedNeedsYouIDs: [String]
        var displayedVisibleUserIDs: [String]
        var allUserThreadIDs: Set<String>
        var coordinatorThreadID: String?
        /// Threads that new conversations on this device became that no list has had yet, while a list read could
        /// still bring them (`FeedbackRequestsModel.startedUnlisted`): still open, not gone (jai/prhub#231).
        var startedUnlistedIDs: Set<String> = []
        /// The shown chat with the newest message.
        var mostRecentID: String? = nil
        var isIssueMode: Bool = false
        var hasActiveSearch: Bool = false
        var hasLoadedList: Bool = true

        var isEmpty: Bool {
            allUserThreadIDs.isEmpty && (isIssueMode || coordinatorThreadID == nil)
        }
    }

    struct State: Equatable, Sendable {
        var selection: FeedbackRoute?
        var origin: SelectionOrigin
        var columnVisibility: ColumnVisibility
        /// True when the sidebar was auto-collapsed for an overlay selection so widening to `.beside` restores it.
        var autoCollapsedOverlay: Bool

        static let initial = State(selection: nil, origin: .none, columnVisibility: .all, autoCollapsedOverlay: false)
    }

    /// Environment inputs supplied alongside `state` and `action` to `reduce(state:context:action:)`.
    struct Context: Equatable, Sendable {
        var sizeClass: LayoutClass
        var presentation: SplitPresentation
        var savedID: String?
        var list: ListSnapshot
        var pinnedOpenChatID: String? = nil
        var resolvedCurrentThreadID: String? = nil
    }

    enum Action: Equatable, Sendable {
        case reconcile
        case sizeClassChanged(from: LayoutClass, target: LayoutClass)
        case presentationChanged
        case userSelect(FeedbackRoute)
        case userCompose(FeedbackRoute)
        case openRequest(FeedbackRoute)
        case compactPopToList
        case userSetColumnVisibility(ColumnVisibility)
    }

    struct Output: Equatable, Sendable {
        var state: State
        var persistChatID: String?
        var shouldEnsureSidebarVisible: Bool
        var shouldDismissOverlay: Bool

        static func keep(
            _ state: State,
            persistChatID: String? = nil,
            ensureSidebar: Bool = false,
            dismissOverlay: Bool = false
        ) -> Output {
            Output(
                state: state,
                persistChatID: persistChatID,
                shouldEnsureSidebarVisible: ensureSidebar,
                shouldDismissOverlay: dismissOverlay
            )
        }
    }

    /// Single pure state transition function enforcing all selection and column visibility rules.
    static func reduce(state: State, context: Context, action: Action) -> Output {
        switch action {
        case .reconcile:
            reduceReconcile(state: state, context: context)
        case let .sizeClassChanged(from, target):
            reduceSizeClassChange(state: state, context: context, from: from, target: target)
        case .presentationChanged:
            reducePresentationChange(state: state, context: context)
        case let .userSelect(route):
            reduceExplicitOpen(route: route, context: context, persistsSelection: true)
        case let .userCompose(route):
            reduceExplicitOpen(route: route, context: context, persistsSelection: false)
        case let .openRequest(route):
            reduceExplicitOpen(route: route, context: context, persistsSelection: true)
        case .compactPopToList:
            .keep(.initial)
        case let .userSetColumnVisibility(visibility):
            reduceUserColumnVisibility(state: state, visibility: visibility)
        }
    }

    /// Resolves the regular-width selection from `savedID` if present in `list`, otherwise falls back to the most recent
    /// chat shown, else Coordinator when no user chats exist, else `nil` (empty state).
    static func resolveSavedOrFallback(savedID: String?, list: ListSnapshot) -> FeedbackRoute? {
        if let saved = normalizedID(savedID), let restored = restoreSaved(saved, in: list) {
            return restored
        }
        return resolveFallback(in: list)
    }

    /// True when `route` is a live member of `list` (non-archived user thread or active Coordinator).
    static func isListMember(
        _ route: FeedbackRoute,
        in list: ListSnapshot,
        resolvedThreadID: String? = nil
    ) -> Bool {
        switch route {
        case let .thread(id):
            list.allUserThreadIDs.contains(id) || (!list.isIssueMode && list.coordinatorThreadID == id)
        case .coordinator:
            !list.isIssueMode && list.coordinatorThreadID != nil
        case .new:
            resolvedThreadID.map { list.allUserThreadIDs.contains($0) } ?? false
        }
    }
}

private extension FeedbackSelectionPolicy {
    static func reduceUserColumnVisibility(state: State, visibility: ColumnVisibility) -> Output {
        var next = state
        next.columnVisibility = visibility
        if visibility == .all {
            next.autoCollapsedOverlay = false
        }
        return .keep(next)
    }

    static func reduceReconcile(state: State, context: Context) -> Output {
        if context.sizeClass == .compact {
            guard state.origin == .user, let current = state.selection else {
                return .keep(.initial)
            }
            let next = State(selection: current, origin: .user, columnVisibility: .all, autoCollapsedOverlay: false)
            return .keep(next, persistChatID: newlyCreatedThreadIDToPersist(for: current, context: context))
        }
        return reduceRegularReconcile(state: state, context: context)
    }

    static func reduceRegularReconcile(state: State, context: Context) -> Output {
        guard let current = state.selection else {
            return regularAutomaticSelection(savedID: context.savedID, list: context.list)
        }
        if shouldPreserveSelection(current, state: state, context: context) {
            return .keep(state, persistChatID: newlyCreatedThreadIDToPersist(for: current, context: context))
        }
        // Current selection left the list (archived, deleted, or switched to issue mode): fall back per rule 3.
        let fallback = resolveFallback(in: context.list)
        let shouldRevealSidebar = fallback == nil || (context.presentation == .beside && state.autoCollapsedOverlay)
        let next = State(
            selection: fallback,
            origin: fallback == nil ? .none : .automatic,
            columnVisibility: shouldRevealSidebar ? .all : state.columnVisibility,
            autoCollapsedOverlay: shouldRevealSidebar ? false : state.autoCollapsedOverlay
        )
        return .keep(next, ensureSidebar: shouldRevealSidebar)
    }

    static func shouldPreserveSelection(_ current: FeedbackRoute, state: State, context: Context) -> Bool {
        if case .new = current {
            if let startedID = context.resolvedCurrentThreadID {
                return context.list.allUserThreadIDs.contains(startedID)
                    || context.list.startedUnlistedIDs.contains(startedID)
                    || !context.list.hasLoadedList
            }
            return state.origin == .user
        }
        if let pinned = normalizedID(context.pinnedOpenChatID), matchesChatID(current, id: pinned, context: context) {
            return true
        }
        if case .coordinator = current, state.origin == .user, !context.list.isIssueMode {
            return true
        }
        if !context.list.hasLoadedList, context.list.isEmpty, state.origin == .user {
            return true
        }
        return isListMember(current, in: context.list, resolvedThreadID: context.resolvedCurrentThreadID)
    }

    static func reduceSizeClassChange(
        state: State,
        context: Context,
        from: LayoutClass,
        target: LayoutClass
    ) -> Output {
        var targetContext = context
        targetContext.sizeClass = target
        guard from != target else {
            return reduceReconcile(state: state, context: targetContext)
        }
        switch (from, target) {
        case (.compact, .regular):
            return reduceUnfold(state: state, context: targetContext)
        case (.regular, .compact):
            return reduceFold(state: state)
        default:
            return reduceReconcile(state: state, context: targetContext)
        }
    }

    static func reduceUnfold(state: State, context: Context) -> Output {
        guard state.origin == .user, let active = state.selection,
              shouldPreserveSelection(active, state: state, context: context)
        else {
            return regularAutomaticSelection(savedID: context.savedID, list: context.list)
        }
        let collapseOverlay = context.presentation == .overlay
        let next = State(
            selection: active,
            origin: .user,
            columnVisibility: collapseOverlay ? .detailOnly : .all,
            autoCollapsedOverlay: collapseOverlay
        )
        return .keep(next, ensureSidebar: !collapseOverlay, dismissOverlay: collapseOverlay)
    }

    static func reduceFold(state: State) -> Output {
        // Fold never traps the user in an automatically selected detail; only user-opened chats/drafts remain pushed.
        guard state.origin == .user, let active = state.selection else {
            return .keep(.initial)
        }
        return .keep(State(selection: active, origin: .user, columnVisibility: .all, autoCollapsedOverlay: false))
    }

    static func regularAutomaticSelection(savedID: String?, list: ListSnapshot) -> Output {
        let resolved = resolveSavedOrFallback(savedID: savedID, list: list)
        let next = State(
            selection: resolved,
            origin: resolved == nil ? .none : .automatic,
            columnVisibility: .all,
            autoCollapsedOverlay: false
        )
        return .keep(next, ensureSidebar: true)
    }

    static func reducePresentationChange(state: State, context: Context) -> Output {
        guard context.sizeClass == .regular else { return .keep(state) }
        if context.presentation == .overlay,
           context.pinnedOpenChatID != nil,
           state.selection != nil,
           state.columnVisibility != .detailOnly {
            var next = state
            next.autoCollapsedOverlay = true
            next.columnVisibility = .detailOnly
            return .keep(next, dismissOverlay: true)
        }
        if context.presentation == .beside, state.autoCollapsedOverlay, state.columnVisibility == .detailOnly {
            var next = state
            next.autoCollapsedOverlay = false
            next.columnVisibility = .all
            return .keep(next, ensureSidebar: true)
        }
        return .keep(state)
    }

    static func reduceExplicitOpen(route: FeedbackRoute, context: Context, persistsSelection: Bool) -> Output {
        let persistID = persistsSelection ? persistableID(for: route, context: context) : nil
        if context.sizeClass == .compact {
            let next = State(selection: route, origin: .user, columnVisibility: .all, autoCollapsedOverlay: false)
            return .keep(next, persistChatID: persistID)
        }
        let collapseOverlay = context.presentation == .overlay
        let next = State(
            selection: route,
            origin: .user,
            columnVisibility: collapseOverlay ? .detailOnly : .all,
            autoCollapsedOverlay: collapseOverlay
        )
        return .keep(next, persistChatID: persistID, dismissOverlay: collapseOverlay)
    }

    static func restoreSaved(_ savedID: String, in list: ListSnapshot) -> FeedbackRoute? {
        if list.allUserThreadIDs.contains(savedID) {
            if !list.hasActiveSearch
                || list.displayedNeedsYouIDs.contains(savedID)
                || list.displayedVisibleUserIDs.contains(savedID) {
                return .thread(savedID)
            }
        }
        if !list.isIssueMode, !list.hasActiveSearch, let coordID = list.coordinatorThreadID, savedID == coordID {
            return .coordinator
        }
        return nil
    }

    static func resolveFallback(in list: ListSnapshot) -> FeedbackRoute? {
        let shown = [list.mostRecentID].compactMap(\.self) + list.displayedNeedsYouIDs + list.displayedVisibleUserIDs
        if let id = shown.first(where: { list.allUserThreadIDs.contains($0) }) {
            return .thread(id)
        }
        if !list.isIssueMode, !list.hasActiveSearch, list.allUserThreadIDs.isEmpty, list.coordinatorThreadID != nil {
            return .coordinator
        }
        return nil
    }

    static func persistableID(for route: FeedbackRoute, context: Context) -> String? {
        switch route {
        case let .thread(id):
            normalizedID(id)
        case .coordinator:
            normalizedID(context.list.coordinatorThreadID ?? context.resolvedCurrentThreadID)
        case .new:
            normalizedID(context.resolvedCurrentThreadID)
        }
    }

    static func newlyCreatedThreadIDToPersist(for route: FeedbackRoute, context: Context) -> String? {
        switch route {
        case .new, .coordinator:
            guard let id = normalizedID(context.resolvedCurrentThreadID), id != normalizedID(context.savedID) else {
                return nil
            }
            return id
        case .thread:
            return nil
        }
    }

    static func matchesChatID(_ route: FeedbackRoute, id: String, context: Context) -> Bool {
        switch route {
        case let .thread(threadID):
            threadID == id
        case .coordinator:
            context.list.coordinatorThreadID == id || context.resolvedCurrentThreadID == id
        case .new:
            context.resolvedCurrentThreadID == id
        }
    }

    static func normalizedID(_ raw: String?) -> String? {
        let trimmed = raw?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return trimmed.isEmpty ? nil : trimmed
    }
}
