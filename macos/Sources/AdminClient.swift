import Foundation

/// Typed client for the agent's local admin API (HTTP+JSON over the unix
/// socket `admin.sock`, reachable only by this Mac user).
struct AdminClient: Sendable {
    var socketPath: String

    struct APIError: LocalizedError {
        let status: Int
        let message: String
        var fieldErrors: [FieldError] = []
        var errorDescription: String? { message }
    }

    /// Default socket: $TERMCTL_ADMIN_SOCKET, else the agent's config dir.
    static var defaultSocketPath: String {
        if let env = ProcessInfo.processInfo.environment["TERMCTL_ADMIN_SOCKET"], !env.isEmpty {
            return env
        }
        let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first!
        return base.appendingPathComponent("termctl-agent/admin.sock").path
    }

    // MARK: - transport

    func raw(_ method: String, _ path: String, body: Data? = nil, timeout: TimeInterval = 60) async throws -> Data {
        let resp = try await UnixHTTP.request(socketPath: socketPath, method: method, path: path,
                                              body: body, timeout: timeout)
        guard (200..<300).contains(resp.status) else {
            let body = try? AdminJSON.decoder.decode(APIErrorBody.self, from: resp.body)
            let msg = body?.error ?? String(data: resp.body, encoding: .utf8) ?? "HTTP \(resp.status)"
            throw APIError(status: resp.status, message: msg, fieldErrors: body?.errors ?? [])
        }
        return resp.body
    }

    func get<T: Decodable>(_ path: String, as: T.Type = T.self) async throws -> T {
        try AdminJSON.decoder.decode(T.self, from: try await raw("GET", path))
    }

    func send<T: Decodable, B: Encodable>(_ method: String, _ path: String, _ body: B,
                                          as: T.Type = T.self, timeout: TimeInterval = 60) async throws -> T {
        let data = try await raw(method, path, body: try AdminJSON.encoder.encode(body), timeout: timeout)
        return try AdminJSON.decoder.decode(T.self, from: data)
    }

    func call(_ method: String, _ path: String, body: Data? = nil) async throws {
        _ = try await raw(method, path, body: body)
    }

    /// Builds "path?query", encoding "+" too (Go decodes a bare "+" as space).
    static func pathWithQuery(_ path: String, _ items: [URLQueryItem]) -> String {
        var c = URLComponents()
        c.queryItems = items
        let query = (c.percentEncodedQuery ?? "").replacingOccurrences(of: "+", with: "%2B")
        return query.isEmpty ? path : path + "?" + query
    }

    private static func q(_ s: String) -> String {
        s.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed.subtracting(CharacterSet(charactersIn: "/?&=+"))) ?? s
    }

    // MARK: - status & settings

    func status() async throws -> AgentStatus { try await get("/v1/status") }
    func openPairing() async throws -> AgentStatus {
        try AdminJSON.decoder.decode(AgentStatus.self, from: try await raw("POST", "/v1/pairing"))
    }
    func settings() async throws -> AgentSettings { try await get("/v1/settings") }
    func putSettings(_ s: AgentSettings) async throws -> PutSettingsResult { try await send("PUT", "/v1/settings", s) }
    /// Dry run of putSettings: returns field errors, never saves.
    func validateSettings(_ s: AgentSettings) async throws -> ValidateResult {
        try await send("POST", "/v1/settings/validate", s)
    }

    // MARK: - podman

    func podman() async throws -> PodmanHealth { try await get("/v1/podman") }
    func startMachine() async throws -> PodmanHealth {
        try AdminJSON.decoder.decode(PodmanHealth.self, from: try await raw("POST", "/v1/podman/start-machine", timeout: 200))
    }
    /// Builds the space image; returns the build log. Failures carry the log too.
    func buildImage() async throws -> String {
        let resp = try await UnixHTTP.request(socketPath: socketPath, method: "POST",
                                              path: "/v1/podman/build-image", timeout: 16 * 60)
        let r = try? AdminJSON.decoder.decode(BuildResult.self, from: resp.body)
        if !(200..<300).contains(resp.status) {
            throw APIError(status: resp.status, message: (r?.error ?? "build failed") + "\n\n" + (r?.output ?? ""))
        }
        return r?.output ?? ""
    }

    // MARK: - spaces

    func spaces() async throws -> [SpaceView] { try await get("/v1/spaces") }
    func createSpace(_ s: SpaceSpec) async throws -> SpaceView { try await send("POST", "/v1/spaces", s) }
    func updateSpace(_ s: SpaceSpec) async throws -> SpaceView { try await send("PUT", "/v1/spaces/\(Self.q(s.id))", s) }
    func deleteSpace(_ id: String) async throws { try await call("DELETE", "/v1/spaces/\(Self.q(id))") }
    func startSpace(_ id: String) async throws {
        _ = try await raw("POST", "/v1/spaces/\(Self.q(id))/start", timeout: 150)
    }
    func stopSpace(_ id: String) async throws { try await call("POST", "/v1/spaces/\(Self.q(id))/stop") }

    // MARK: - users

    func users() async throws -> [GuestUser] { try await get("/v1/users") }
    func createUser(_ name: String, password: String, spec: UserSpec) async throws -> GuestUser {
        try await send("POST", "/v1/users", CreateUserRequest(username: name, password: password, spec: spec))
    }
    func updateUser(_ name: String, spec: UserSpec) async throws -> GuestUser {
        try await send("PUT", "/v1/users/\(Self.q(name))", spec)
    }
    func deleteUser(_ name: String) async throws { try await call("DELETE", "/v1/users/\(Self.q(name))") }
    /// A termctl://join invite link for a guest (never contains the password).
    func invite(_ name: String) async throws -> InviteResult {
        try AdminJSON.decoder.decode(InviteResult.self, from: try await raw("POST", "/v1/users/\(Self.q(name))/invite"))
    }
    func setPassword(_ name: String, _ password: String) async throws {
        try await call("POST", "/v1/users/\(Self.q(name))/password",
                       body: try AdminJSON.encoder.encode(["password": password]))
    }

    // MARK: - devices & sessions

    func devices() async throws -> [DeviceToken] { try await get("/v1/devices") }
    func revokeDevice(_ id: String) async throws { try await call("DELETE", "/v1/devices/\(Self.q(id))") }
    func sessions() async throws -> [LiveSession] { try await get("/v1/sessions") }
    func killSession(_ id: String) async throws { try await call("DELETE", "/v1/sessions/\(Self.q(id))") }

    // MARK: - audit

    struct AuditQuery: Equatable {
        var types: String = ""  // comma-separated
        var space: String = ""
        var actor: String = ""
        var session: String = ""
        var text: String = ""
        var before: UInt64? = nil
        var limit: Int = 200
    }

    func audit(_ query: AuditQuery) async throws -> [AuditEntry] {
        var items: [URLQueryItem] = [.init(name: "limit", value: String(query.limit))]
        if !query.types.isEmpty { items.append(.init(name: "type", value: query.types.replacingOccurrences(of: " ", with: ""))) }
        if !query.space.isEmpty { items.append(.init(name: "space", value: query.space)) }
        if !query.actor.isEmpty { items.append(.init(name: "actor", value: query.actor)) }
        if !query.session.isEmpty { items.append(.init(name: "session", value: query.session)) }
        if !query.text.isEmpty { items.append(.init(name: "q", value: query.text)) }
        if let b = query.before { items.append(.init(name: "before", value: String(b))) }
        return try await get(Self.pathWithQuery("/v1/audit", items))
    }

    /// Verifies the local hash chain; with remote, also the anchored heads.
    func verifyAudit(remote: Bool = false) async throws -> VerifyResult {
        let path = remote ? "/v1/audit/verify?remote=1" : "/v1/audit/verify"
        return try AdminJSON.decoder.decode(VerifyResult.self, from: try await raw("POST", path, timeout: 300))
    }

    /// Command lines reconstructed from a recording's typed input.
    func commands(path: String) async throws -> [TypedCommand] {
        try await get(Self.pathWithQuery("/v1/recordings/commands", [.init(name: "path", value: path)]))
    }

    /// Downloads a recording (already gunzipped by the transport).
    func recording(path: String) async throws -> Data {
        try await raw("GET", Self.pathWithQuery("/v1/recordings", [.init(name: "path", value: path)]), timeout: 120)
    }
}
