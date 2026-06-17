import XCTest

/// End-to-end UI test against a live agent on the same machine.
///
/// Verifies the exact flow that was broken: discover → connect → (auto-auth via
/// stored token, or pair) → create a session → land on the terminal screen with
/// the connection still alive and the keyboard up. The regression we guard
/// against: navigating into the terminal used to tear the WebSocket down (the
/// session died instantly) and no keyboard ever appeared.
///
/// Requires the Go agent running on this machine. Pass the current 6-digit
/// pairing code via the `TERMCTL_PAIR_CODE` environment variable in case the
/// device has no stored token yet.
final class TermctlUITests: XCTestCase {
    func testDiscoverPairAndOpenTerminal() throws {
        let app = XCUIApplication()
        app.launch()

        // 1. The agent should be discovered on the LAN.
        let machine = app.buttons["MacBook-Air-2024.local"].firstMatch
        let cell = machine.waitForExistence(timeout: 10)
            ? machine
            : app.staticTexts["MacBook-Air-2024.local"].firstMatch
        XCTAssertTrue(cell.waitForExistence(timeout: 10), "agent was not discovered — is it running?")
        cell.tap()

        // 2. Either we auto-authenticate (stored token) and see the session
        //    list, or we get the pairing form and must enter the code.
        let newTerminal = app.buttons["New Terminal"].firstMatch
        if !newTerminal.waitForExistence(timeout: 6) {
            let field = app.textFields.firstMatch
            XCTAssertTrue(field.waitForExistence(timeout: 4), "neither session list nor pairing form appeared")
            // This device isn't paired yet and no code was supplied — skip
            // rather than fail. Provide the agent's current 6-digit code via the
            // TERMCTL_PAIR_CODE environment variable to exercise the pairing leg.
            let code = ProcessInfo.processInfo.environment["TERMCTL_PAIR_CODE"] ?? ""
            try XCTSkipUnless(code.count == 6, "no stored token and no TERMCTL_PAIR_CODE provided")
            field.tap()
            field.typeText(code)
            app.buttons["Pair"].firstMatch.tap()
            XCTAssertTrue(newTerminal.waitForExistence(timeout: 8), "pairing did not reach the session list")
        }

        // 3. Create a session — this is the navigation that used to kill the
        //    connection before the session could be used.
        newTerminal.tap()

        // 4. We must land on the terminal screen (nav title "Terminal <id>"),
        //    proving the session was created and survived navigation.
        let onTerminal = app.navigationBars.element(boundBy: 0)
            .staticTexts.matching(NSPredicate(format: "label BEGINSWITH 'Terminal'")).firstMatch
        XCTAssertTrue(onTerminal.waitForExistence(timeout: 8),
                      "did not reach the terminal screen — session was not created")

        // 5. The key accessory bar must be up so the user can type. (We check
        //    the bar's keys rather than app.keyboards: a simulator with the
        //    Mac's hardware keyboard attached shows the bar but not the on-screen
        //    QWERTY, which would make a strict keyboard check flaky.)
        XCTAssertTrue(app.buttons["ctrl"].waitForExistence(timeout: 5),
                      "key accessory bar missing — terminal not first responder")

        // Capture the live terminal for the record.
        let shot = XCTAttachment(screenshot: app.screenshot())
        shot.name = "terminal-connected"
        shot.lifetime = .keepAlways
        add(shot)
    }
}
