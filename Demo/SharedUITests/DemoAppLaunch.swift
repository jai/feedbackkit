import XCTest

extension XCUIApplication {
    /// The demo app, with its stderr sent to /dev/null (`DemoStderr`).
    ///
    /// XCTest launches the app with `OS_ACTIVITY_DT_MODE` set, which copies every log line to stderr, XCTest's own
    /// query logging included. Writes to the slow terminal on hosted runners blocked the main thread mid-query, and
    /// queries timed out (#58). The variable cannot be turned off from here: any value, even NO or empty, keeps the copy.
    /// Nonisolated like the tests that call it outside the main actor, as `XCUIApplication()` was.
    nonisolated static func demo() -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment["FEEDBACKDEMO_DISCARD_STDERR"] = "1"
        return app
    }
}
