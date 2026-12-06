import Foundation

/// A configurable builder agent and model preset offered by FeedbackKit's composer Model Chooser.
///
/// Host apps can supply their own presets (or use `FeedbackModelOption.defaultOptions`) and always include
/// `FeedbackModelOption.auto` to let the coordinator choose automatically.
public struct FeedbackModelOption: Identifiable, Hashable, Codable, Sendable {
    public let id: String
    /// Full display name shown inside the model chooser menu.
    public let label: String
    /// Compact name rendered inside the composer pill.
    public let shortLabel: String
    /// Optional concise description shown below `label` in the menu.
    public let detail: String?
    /// Optional wire `preferredAgent` slug sent to the Worker (`nil` for automatic selection).
    public let agent: String?
    /// Optional wire `preferredModel` identifier sent to the Worker (`nil` for automatic selection).
    public let model: String?

    /// True when no explicit agent or model is pinned (coordinator chooses automatically).
    public var isAuto: Bool {
        agent == nil && model == nil
    }

    public init(
        id: String,
        label: String,
        shortLabel: String? = nil,
        detail: String? = nil,
        agent: String?,
        model: String?
    ) {
        self.id = id
        self.label = label
        self.shortLabel = shortLabel ?? label
        self.detail = detail
        self.agent = Self.normalizedAgent(agent)
        self.model = Self.normalizedModel(model)
    }

    /// Default automatic routing option: sends no explicit model pin so the coordinator picks the best fit.
    public static let auto = FeedbackModelOption(
        id: "auto",
        label: "Auto",
        shortLabel: "Auto",
        detail: "Let the coordinator pick the best model",
        agent: nil,
        model: nil
    )

    /// Generic public presets used when a host app does not configure custom model options.
    public static let defaultOptions: [FeedbackModelOption] = [
        .auto,
        FeedbackModelOption(
            id: "claude-sonnet-4-6",
            label: "Claude Sonnet",
            shortLabel: "Sonnet",
            detail: "Balanced coding & UI",
            agent: "claude",
            model: "claude-sonnet-4-6"
        ),
        FeedbackModelOption(
            id: "claude-opus-4-6",
            label: "Claude Opus",
            shortLabel: "Opus",
            detail: "Deep architecture & debugging",
            agent: "claude",
            model: "claude-opus-4-6"
        ),
        FeedbackModelOption(
            id: "gpt-5-codex",
            label: "Codex",
            shortLabel: "Codex",
            detail: "Fast autonomous refactors",
            agent: "codex",
            model: "gpt-5-codex"
        ),
    ]

    /// Normalizes a wire agent slug (`[a-z0-9._-]`, 1..40 chars) or returns `nil` when empty or invalid.
    public static func normalizedAgent(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !trimmed.isEmpty, trimmed.count <= 40 else { return nil }
        guard trimmed.unicodeScalars.allSatisfy(Self.isAgentScalar) else { return nil }
        return trimmed
    }

    /// Normalizes a wire model identifier (`[A-Za-z0-9._:/-]`, 1..80 chars) or returns `nil` when empty or invalid.
    public static func normalizedModel(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed.count <= 80 else { return nil }
        guard trimmed.unicodeScalars.allSatisfy(Self.isModelScalar) else { return nil }
        return trimmed
    }

    /// Resolves a persisted `(agent, model)` preference against `options`, synthesizing a clean display option if the
    /// server returned a custom identifier outside the host's preset list.
    static func resolve(
        agent: String?,
        model: String?,
        in options: [FeedbackModelOption],
        fallback: FeedbackModelOption = .auto
    ) -> FeedbackModelOption {
        let normAgent = normalizedAgent(agent)
        let normModel = normalizedModel(model)
        if normAgent == nil, normModel == nil {
            return options.first(where: \.isAuto) ?? fallback
        }
        if let exact = options.first(where: { $0.agent == normAgent && $0.model == normModel }) {
            return exact
        }
        if let normModel, let byModel = options.first(where: { $0.model == normModel }) {
            return byModel
        }
        let display = normModel ?? normAgent ?? fallback.label
        return FeedbackModelOption(
            id: "\(normAgent ?? "custom")-\(display)",
            label: display,
            shortLabel: display,
            detail: normAgent,
            agent: normAgent,
            model: normModel
        )
    }

    private static func isAgentScalar(_ scalar: UnicodeScalar) -> Bool {
        switch scalar.value {
        case 48...57, 97...122, 45, 46, 95:
            true
        default:
            false
        }
    }

    private static func isModelScalar(_ scalar: UnicodeScalar) -> Bool {
        switch scalar.value {
        case 48...57, 65...90, 97...122, 45, 46, 47, 58, 95:
            true
        default:
            false
        }
    }
}

/// Tri-state wire update for optional preferred agent/model fields so absent, explicit `null` reset, and set remain distinct.
enum FeedbackPreferenceUpdate: Equatable, Sendable {
    case unchanged
    case clear
    case set(String)
}

/// Holds configurable Model Chooser presets and per-route selections for `FeedbackRequestsModel`.
struct FeedbackModelChooserState: Equatable, Sendable {
    var options: [FeedbackModelOption] = FeedbackModelOption.defaultOptions
    var defaultOption: FeedbackModelOption = .auto
    var isVisible = true
    var selections: [String: FeedbackModelOption] = [:]
}

/// Configurable builder model selection state on `FeedbackRequestsModel`.
extension FeedbackRequestsModel {
    /// Configurable builder model presets offered in the composer Model Chooser chip.
    public var modelOptions: [FeedbackModelOption] {
        get { modelChooserState.options }
        set { modelChooserState.options = newValue }
    }

    /// Initial selection for new drafts and threads without a stored model preference.
    public var defaultModelOption: FeedbackModelOption {
        get { modelChooserState.defaultOption }
        set { modelChooserState.defaultOption = newValue }
    }

    /// Controls whether the composer renders the Model Chooser chip for agent-backed feedback.
    public var showsModelChooser: Bool {
        get { modelChooserState.isVisible }
        set { modelChooserState.isVisible = newValue }
    }

    /// Returns the active model choice for a feedback thread (or the default option for a new unsent draft).
    public func selectedModel(for threadID: String?) -> FeedbackModelOption {
        if let threadID {
            return selectedModel(for: .thread(threadID))
        }
        return defaultModelOption
    }

    /// Selects a preferred builder model for an existing thread or sets the default choice when `threadID` is `nil`.
    public func selectModel(_ option: FeedbackModelOption, for threadID: String? = nil) {
        if let threadID {
            selectModel(option, for: .thread(threadID))
        } else {
            defaultModelOption = option
        }
    }

    func selectedModel(for route: FeedbackRoute) -> FeedbackModelOption {
        if let explicit = modelChooserState.selections[route.box] {
            return explicit
        }
        if let threadID = thread(for: route) {
            if let explicit = modelChooserState.selections[threadID] {
                return explicit
            }
            if let currentChat = chat(for: route),
               currentChat.preferredAgent != nil || currentChat.preferredModel != nil {
                return FeedbackModelOption.resolve(
                    agent: currentChat.preferredAgent,
                    model: currentChat.preferredModel,
                    in: modelOptions,
                    fallback: defaultModelOption
                )
            }
            if let listed = list.threads.first(where: { $0.id == threadID }),
               listed.preferredAgent != nil || listed.preferredModel != nil {
                return FeedbackModelOption.resolve(
                    agent: listed.preferredAgent,
                    model: listed.preferredModel,
                    in: modelOptions,
                    fallback: defaultModelOption
                )
            }
        }
        return defaultModelOption
    }

    func selectModel(_ option: FeedbackModelOption, for route: FeedbackRoute) {
        modelChooserState.selections[route.box] = option
        if let threadID = thread(for: route) {
            modelChooserState.selections[threadID] = option
        }
    }

    /// Computes wire updates for `preferredAgent` and `preferredModel` on a message send:
    /// omits both when Auto is untouched, sends explicit `null` when clearing a prior pin back to Auto, and sends strings when pinned.
    func preferenceUpdates(
        for route: FeedbackRoute,
        existingThread: String?
    ) -> (agent: FeedbackPreferenceUpdate, model: FeedbackPreferenceUpdate) {
        let choice = selectedModel(for: route)
        let priorChat = existingThread.flatMap { chats[$0] }
        let priorThread = existingThread.flatMap { id in list.threads.first { $0.id == id } }
        let hadPriorPin = priorChat?.preferredAgent != nil || priorChat?.preferredModel != nil
            || priorThread?.preferredAgent != nil || priorThread?.preferredModel != nil

        if choice.isAuto {
            let explicitlyCleared = modelChooserState.selections[route.box]?.isAuto == true
                || existingThread.flatMap { modelChooserState.selections[$0]?.isAuto } == true
            if hadPriorPin, explicitlyCleared {
                return (.clear, .clear)
            }
            return (.unchanged, .unchanged)
        }
        return (
            choice.agent.map(FeedbackPreferenceUpdate.set) ?? (hadPriorPin ? .clear : .unchanged),
            choice.model.map(FeedbackPreferenceUpdate.set) ?? (hadPriorPin ? .clear : .unchanged)
        )
    }

    func carryModelSelection(from route: FeedbackRoute, to threadID: String) {
        if let selected = modelChooserState.selections[route.box] {
            modelChooserState.selections[threadID] = selected
        }
    }
}
