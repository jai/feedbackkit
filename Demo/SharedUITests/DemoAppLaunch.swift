import XCTest

extension XCUIApplication {
    /// The demo app, launched without the unified log copied to its stderr.
    ///
    /// XCTest launches the app with `OS_ACTIVITY_DT_MODE=YES`, so every log line goes to stderr too, XCTest's own
    /// logging of each query included: 1-4 MB per test. On hosted runners that stderr is a terminal drained slowly,
    /// so the main thread blocked in `writev` for seconds in the middle of a query, and queries timed out (#58).
    /// Nonisolated like the tests that call it outside the main actor, as `XCUIApplication()` was.
    nonisolated static func demo() -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment["OS_ACTIVITY_DT_MODE"] = "NO"
        return app
    }
}
