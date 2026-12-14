import FeedbackKit
import SwiftUI

/// FeedbackKit's demo: `FeedbackRequestsView` over a mock Worker in the app, with a switch for who is sending.
@main
struct FeedbackDemoApp: App {
    @State private var demo = DemoState()

    #if os(macOS)
    init() { UserDefaults.standard.set(true, forKey: "ApplePersistenceIgnoreState") }
    #endif

    var body: some Scene {
        WindowGroup {
            DemoRootView(demo: demo)
                #if os(macOS)
                .background(FitWindowToVisibleScreen())
                #endif
        }
        #if os(macOS)
        .defaultSize(width: 980, height: 680)
        #endif
    }
}

/// The role switch over the Feedback screen. Holding the Demo badge opens the hidden Worker setting.
struct DemoRootView: View {
    @Bindable var demo: DemoState
    @State private var showsWorkerSetting = false
    @State private var lastThreadAction = ""
    private var isFixture: Bool { ProcessInfo.processInfo.environment["FEEDBACKKIT_LIVE_FIXTURE"] != nil }
    /// As in an app with its own thread page (Agent Pager), whose thread is not there yet.
    private var isHosted: Bool { ProcessInfo.processInfo.arguments.contains("-DemoHostedChat") }
    private var feedback: FeedbackRequestsView {
        isHosted ? FeedbackRequestsView(model: demo.model) { _ in nil } : FeedbackRequestsView(model: demo.model)
    }

    private var showsThreadControls: Bool { ProcessInfo.processInfo.arguments.contains("-DemoThreadControls") }
    private var isDelayedSwapModel: Bool { ProcessInfo.processInfo.arguments.contains("-DemoDelayedSwapModel") }
    private var isSearchHostShell: Bool { ProcessInfo.processInfo.arguments.contains("-DemoSearchHostShell") }
    private var isSearchDisabled: Bool { ProcessInfo.processInfo.arguments.contains("-DemoSearchDisabled") }
    private var isSearchExternal: Bool { ProcessInfo.processInfo.arguments.contains("-DemoSearchExternal") }

    private var captureScheme: ColorScheme? {
        switch ProcessInfo.processInfo.environment["FEEDBACKKIT_DEMO_APPEARANCE"] {
        case "dark": .dark
        case "light", "large": .light
        default: nil
        }
    }

    var body: some View {
        Group {
            if demo.isDelayedFirstLoadMode {
                DemoDelayedHostShell(demo: demo, swapsModel: isDelayedSwapModel)
            } else if isSearchHostShell {
                DemoSearchHostShell(
                    demo: demo,
                    disablesSearch: isSearchDisabled,
                    usesExternalSearch: isSearchExternal
                )
            } else if DemoHostNavigation.isRequested {
                DemoHostNavigation(demo: demo)
            } else if ProcessInfo.processInfo.arguments.contains("-DemoMoreTab") {
                DemoMoreTabShell(feedback: feedback)
            } else {
                demoContent
            }
        }
        .preferredColorScheme(captureScheme)
        .demoPullToRefreshProbeIfRequested()
        .transformEnvironment(\.dynamicTypeSize) { @Sendable size in
            if ProcessInfo.processInfo.environment["FEEDBACKKIT_DEMO_APPEARANCE"] == "large" { size = .accessibility3 }
        }
        .task(id: demo.live) { await demo.resolveDirect() }
        .sheet(isPresented: $showsWorkerSetting) {
            LiveWorkerSheet(settings: demo.live) { demo.apply($0) }
        }
    }

    private var demoContent: some View {
        VStack(spacing: 0) {
            DemoBar(demo: demo, openWorkerSetting: { showsWorkerSetting = true })
            Divider()
            if !lastThreadAction.isEmpty {
                Text(lastThreadAction).accessibilityIdentifier("demo-thread-action")
            }
            if let error = demo.directError {
                Text(error).accessibilityIdentifier("demo-direct-error")
            }
            if demo.needsDirectConnection {
                if demo.directError == nil {
                    ProgressView("Connecting direct feedback…")
                }
                Spacer()
            } else {
                feedback
                    .threadRows(label: { thread in
                        guard showsThreadControls || isFixture else { return nil }
                        return AnyView(ChatThreadRow(title: thread.title, context: "Demo agent", about: "Shared conversation row") {
                            Text("Working")
                        } chips: {
                            Text("Demo chip")
                        })
                    }, actions: { thread in
                        guard showsThreadControls || isFixture else { return ChatThreadActions() }
                        return ChatThreadActions(archive: {
                            lastThreadAction = "Archive hook: \(thread.title)"
                            return .success(())
                        }, delete: {
                            lastThreadAction = "Delete hook: \(thread.title)"
                            return .success(())
                        })
                    })
                    .id(demo.modelKey)
            }
        }
    }
}

/// Hosts `FeedbackRequestsView` inside a 6-tab `TabView` so Feedback sits under iOS's `More` navigation controller,
/// matching host apps with more tabs than the bar holds.
private struct DemoMoreTabShell: View {
    let feedback: FeedbackRequestsView
    @State private var selectedTab = 0

    var body: some View {
        #if os(iOS)
        TabView(selection: $selectedTab) {
            Tab("Home", systemImage: "house", value: 0) { Text("Home") }
            Tab("Inbox", systemImage: "tray", value: 1) { Text("Inbox") }
            Tab("Notes", systemImage: "note.text", value: 2) { Text("Notes") }
            Tab("Lists", systemImage: "list.bullet", value: 3) { Text("Lists") }
            Tab("Activity", systemImage: "bell", value: 4) { Text("Activity") }
            Tab("Feedback", systemImage: "bubble.left.and.bubble.right", value: 5) { feedback }
        }
        #else
        feedback
        #endif
    }
}

/// Hosts `FeedbackRequestsView` inside a native tab bar (iOS) or split-view sidebar (macOS) starting on Feedback so UI
/// tests can verify leaving/returning clears search state, plus `.search(.disabled)` and `.search(.external($query))`.
private struct DemoSearchHostShell: View {
    enum Section: Hashable {
        case home
        case feedback
    }

    @Bindable var demo: DemoState
    let disablesSearch: Bool
    let usesExternalSearch: Bool
    @State private var selected: Section = .feedback
    @State private var hostQuery = ""

    var body: some View {
        #if os(iOS)
        TabView(selection: $selected) {
            Tab("Home", systemImage: "house", value: Section.home) {
                Text("Home screen")
                    .accessibilityIdentifier("demo-home-screen")
            }
            Tab("Feedback", systemImage: "bubble.left.and.bubble.right", value: Section.feedback) {
                feedbackContent
            }
        }
        #else
        NavigationSplitView {
            List(selection: Binding(
                get: { Optional(selected) },
                set: { if let next = $0 { selected = next } }
            )) {
                Label("Home", systemImage: "house")
                    .tag(Section.home)
                    .accessibilityIdentifier("demo-sidebar-home")
                Label("Feedback", systemImage: "bubble.left.and.bubble.right")
                    .tag(Section.feedback)
                    .accessibilityIdentifier("demo-sidebar-feedback")
            }
            .navigationSplitViewColumnWidth(min: 150, ideal: 180, max: 220)
        } detail: {
            switch selected {
            case .home:
                Text("Home screen")
                    .accessibilityIdentifier("demo-home-screen")
            case .feedback:
                feedbackContent
            }
        }
        #endif
    }

    @ViewBuilder private var feedbackContent: some View {
        if usesExternalSearch {
            VStack(spacing: 0) {
                HStack(spacing: 8) {
                    TextField("Host search", text: $hostQuery)
                        .textFieldStyle(.roundedBorder)
                        .accessibilityIdentifier("demo-host-search-field")
                    if !hostQuery.isEmpty {
                        Button("Clear") { hostQuery = "" }
                            .accessibilityIdentifier("demo-host-search-clear")
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                Divider()
                FeedbackRequestsView(model: demo.model)
                    .search(.external($hostQuery))
            }
        } else if disablesSearch {
            FeedbackRequestsView(model: demo.model)
                .search(.disabled)
        } else {
            FeedbackRequestsView(model: demo.model)
        }
    }
}

/// Hosts `FeedbackRequestsView` inside a native tab bar (iOS) or split-view sidebar (macOS) starting on Home so UI
/// regression tests can open the Feedback section cold on a delayed synthetic fetch without leaving the screen.
private struct DemoDelayedHostShell: View {
    enum Section: Hashable {
        case home
        case feedback
    }

    @Bindable var demo: DemoState
    let swapsModel: Bool
    @State private var selected: Section = .home
    @State private var didSwap = false

    var body: some View {
        #if os(iOS)
        TabView(selection: $selected) {
            Tab("Home", systemImage: "house", value: Section.home) {
                Text("Home screen")
                    .accessibilityIdentifier("demo-home-screen")
            }
            Tab("Feedback", systemImage: "bubble.left.and.bubble.right", value: Section.feedback) {
                feedbackTab
            }
        }
        #else
        NavigationSplitView {
            List(selection: Binding(
                get: { Optional(selected) },
                set: { if let next = $0 { selected = next } }
            )) {
                Label("Home", systemImage: "house")
                    .tag(Section.home)
                    .accessibilityIdentifier("demo-sidebar-home")
                Label("Feedback", systemImage: "bubble.left.and.bubble.right")
                    .tag(Section.feedback)
                    .accessibilityIdentifier("demo-sidebar-feedback")
            }
            .navigationSplitViewColumnWidth(min: 150, ideal: 180, max: 220)
        } detail: {
            switch selected {
            case .home:
                Text("Home screen")
                    .accessibilityIdentifier("demo-home-screen")
            case .feedback:
                feedbackTab
            }
        }
        #endif
    }

    private var feedbackTab: some View {
        FeedbackRequestsView(model: demo.model)
            .task(id: selected) {
                guard swapsModel, selected == .feedback, !didSwap else { return }
                try? await Task.sleep(for: .milliseconds(350))
                didSwap = true
                demo.swapDelayedFirstLoadModel()
            }
    }
}

/// The demo's own strip: the badge, the role switch, and what sending does for that role.
private struct DemoBar: View {
    @Bindable var demo: DemoState
    let openWorkerSetting: () -> Void
    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 10) {
                badge
                if demo.isScrollStabilityMode {
                    Button("Simulate live update") {
                        Task { await demo.triggerScrollStabilityLiveUpdate() }
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .accessibilityValue(String(demo.model.count(for: .needsYou)))
                    .accessibilityIdentifier("demo-trigger-live-update")
                    Spacer()
                } else if demo.liveURL == nil {
                    Picker("Sending as", selection: $demo.role) {
                        ForEach(DemoRole.allCases) { role in
                            Text(role.label).tag(role)
                        }
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .accessibilityIdentifier("demo-role")
                } else {
                    Spacer()
                }
            }
            Text(caption)
                .font(.footnote)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityIdentifier("demo-role-summary")
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.bar)
    }

    private var caption: String {
        if let url = demo.liveURL {
            let how = demo.live.isDirect ? "Direct to FeedbackKit, token from" : "Live:"
            return "\(how) \(url.host() ?? url.absoluteString). The Worker decides what your login gets."
        }
        return demo.role.summary
    }

    private var badge: some View {
        Text(demo.liveURL == nil ? "Demo" : (demo.live.isDirect ? "Direct" : "Live"))
            .font(.caption.weight(.bold))
            .foregroundStyle(.white)
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(demo.liveURL == nil ? Color.accentColor : Color.orange, in: .capsule)
            .onLongPressGesture(minimumDuration: 1.2, perform: openWorkerSetting)
            .accessibilityIdentifier("demo-badge")
    }
}

/// The hidden setting: a real Worker's URL and bearer, off by default.
private struct LiveWorkerSheet: View {
    @Environment(\.dismiss) private var dismiss
    @State var settings: LiveWorker
    let save: (LiveWorker) -> Void

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    Toggle("Use a real Worker", isOn: $settings.isEnabled)
                        .accessibilityIdentifier("live-worker-enabled")
                } footer: {
                    Text("Off, the demo runs on its own mock Worker and nothing leaves the device.")
                }
                Section {
                    TextField("https://your-app.workers.dev", text: $settings.url)
                        .textContentType(.URL)
                        .autocorrectionDisabled()
                        #if os(iOS)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        #endif
                    SecureField("Bearer token", text: $settings.token)
                    Toggle("Direct to FeedbackKit", isOn: $settings.isDirect)
                        .accessibilityIdentifier("live-worker-direct")
                } header: {
                    Text("Worker")
                } footer: {
                    Text(settings.isDirect
                        ? "The app backend issues FeedbackKit tokens (POST /feedback/token, sample-worker/); the demo "
                        + "then talks to FeedbackKit itself. The token stays in this device's Keychain."
                        : "The app backend that serves /feedback (docs/api.md). The token stays in this device's "
                        + "Keychain.")
                }
                .disabled(!settings.isEnabled)
            }
            .formStyle(.grouped)
            .navigationTitle("Worker")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") {
                        save(settings)
                        dismiss()
                    }
                    .disabled(settings.isEnabled && settings.baseURL == nil)
                }
            }
        }
        #if os(macOS)
        .frame(minWidth: 420, minHeight: 320)
        #endif
    }
}
