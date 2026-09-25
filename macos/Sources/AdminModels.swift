import Foundation

// Codable mirrors of the agent's admin API types. Keys match the Go JSON tags
// in agent/internal/{config,spaces,auth,ptyhost,audit,adminapi,tunnel}.
// Settings and the *Spec types are sent back with PUT/POST, and the agent
// rejects unknown fields, so they carry exactly the agent's keys.

struct AgentSettings: Codable, Equatable {
    var ownerStartDir: String
    var allowedDirs: [String]
    var port: Int
    var bind: String
    var sandboxRoot: String
    var sharedPaths: [String]
    var auditDir: String
    var retentionDays: Int
    var recordOwnerSessions: Bool
    var logFileReads: Bool
    var fileLogExclude: [String]
    var guestsEnabled: Bool
    var guestTokenTTLHours: Int
    var guestIdleMinutes: Int
    var maxSessionsPerSpace: Int
    var consentNotice: String
    var defaultLimits: Limits
    var relayEnabled: Bool
    var relayURL: String
    var anchorURL: String
    var anchorIntervalMinutes: Int
    var podmanPath: String
    var podmanConnection: String
    var podmanMachine: String
    var spaceImage: String
    var sentinelImage: String
    var startMachine: Bool

    enum CodingKeys: String, CodingKey {
        case ownerStartDir, allowedDirs, port, bind, sandboxRoot, sharedPaths, auditDir, retentionDays,
             recordOwnerSessions, logFileReads, fileLogExclude, guestsEnabled, guestTokenTTLHours,
             guestIdleMinutes, maxSessionsPerSpace, consentNotice, defaultLimits, relayEnabled, relayURL,
             anchorURL, anchorIntervalMinutes, podmanPath, podmanConnection, podmanMachine, spaceImage,
             sentinelImage, startMachine
    }

    /// Tolerant decoding: Go encodes empty slices as null, and older agents
    /// don't send the newer keys.
    init(from d: Decoder) throws {
        let c = try d.container(keyedBy: CodingKeys.self)
        ownerStartDir = try c.decodeIfPresent(String.self, forKey: .ownerStartDir) ?? ""
        allowedDirs = try c.decodeIfPresent([String].self, forKey: .allowedDirs) ?? []
        port = try c.decode(Int.self, forKey: .port)
        bind = try c.decodeIfPresent(String.self, forKey: .bind) ?? ""
        sandboxRoot = try c.decodeIfPresent(String.self, forKey: .sandboxRoot) ?? ""
        sharedPaths = try c.decodeIfPresent([String].self, forKey: .sharedPaths) ?? []
        auditDir = try c.decodeIfPresent(String.self, forKey: .auditDir) ?? ""
        retentionDays = try c.decodeIfPresent(Int.self, forKey: .retentionDays) ?? 0
        recordOwnerSessions = try c.decodeIfPresent(Bool.self, forKey: .recordOwnerSessions) ?? false
        logFileReads = try c.decodeIfPresent(Bool.self, forKey: .logFileReads) ?? false
        fileLogExclude = try c.decodeIfPresent([String].self, forKey: .fileLogExclude) ?? []
        guestsEnabled = try c.decodeIfPresent(Bool.self, forKey: .guestsEnabled) ?? false
        guestTokenTTLHours = try c.decodeIfPresent(Int.self, forKey: .guestTokenTTLHours) ?? 12
        guestIdleMinutes = try c.decodeIfPresent(Int.self, forKey: .guestIdleMinutes) ?? 0
        maxSessionsPerSpace = try c.decodeIfPresent(Int.self, forKey: .maxSessionsPerSpace) ?? 1
        consentNotice = try c.decodeIfPresent(String.self, forKey: .consentNotice) ?? ""
        defaultLimits = try c.decode(Limits.self, forKey: .defaultLimits)
        relayEnabled = try c.decodeIfPresent(Bool.self, forKey: .relayEnabled) ?? false
        relayURL = try c.decodeIfPresent(String.self, forKey: .relayURL) ?? ""
        anchorURL = try c.decodeIfPresent(String.self, forKey: .anchorURL) ?? ""
        anchorIntervalMinutes = try c.decodeIfPresent(Int.self, forKey: .anchorIntervalMinutes) ?? 15
        podmanPath = try c.decodeIfPresent(String.self, forKey: .podmanPath) ?? ""
        podmanConnection = try c.decodeIfPresent(String.self, forKey: .podmanConnection) ?? ""
        podmanMachine = try c.decodeIfPresent(String.self, forKey: .podmanMachine) ?? ""
        spaceImage = try c.decodeIfPresent(String.self, forKey: .spaceImage) ?? ""
        sentinelImage = try c.decodeIfPresent(String.self, forKey: .sentinelImage) ?? ""
        startMachine = try c.decodeIfPresent(Bool.self, forKey: .startMachine) ?? false
    }
}

/// One validation problem (config.FieldError).
struct FieldError: Decodable, Equatable, Hashable {
    let field: String
    let message: String
}

/// POST /v1/settings/validate.
struct ValidateResult: Decodable {
    let ok: Bool
    let errors: [FieldError]?
}

struct Limits: Codable, Equatable, Hashable {
    var cpus: Double
    var memoryMB: Int
    var pids: Int
    /// "none" | "egress" | "full"; nil on older data (then `network` decides).
    var networkMode: String?
    /// Legacy flag (true = full). Cleared when the mode is edited.
    var network: Bool?

    /// The effective network mode, as the agent computes it (Limits.Mode).
    var mode: NetworkMode {
        get {
            if let m = networkMode, let v = NetworkMode(rawValue: m) { return v }
            return network == true ? .full : .none
        }
        set { networkMode = newValue.rawValue; network = nil }
    }
}

enum NetworkMode: String, CaseIterable, Identifiable {
    case none, egress, full
    var id: String { rawValue }
    var title: String {
        switch self {
        case .none: return "None"
        case .egress: return "Internet only (no LAN, no Mac)"
        case .full: return "Full"
        }
    }
    var short: String {
        switch self {
        case .none: return "none"
        case .egress: return "internet only"
        case .full: return "full"
        }
    }
    var explanation: String {
        switch self {
        case .none: return "No network at all: the space can't reach anything."
        case .egress: return "The public internet works (with DNS), but your LAN, this Mac and the Podman VM are blocked."
        case .full: return "Whatever the Podman VM can reach, including your LAN and services on this Mac."
        }
    }
}

struct PutSettingsResult: Decodable {
    let settings: AgentSettings
    let restartRequired: Bool
}

struct Mount: Codable, Equatable, Hashable, Identifiable {
    var host: String
    var name: String
    var readOnly: Bool
    var id: String { name }
}

/// What POST/PUT /v1/spaces accepts (spaces.Space).
struct SpaceSpec: Codable, Equatable {
    var id: String
    var name: String
    var image: String?
    var limits: Limits?
    var mounts: [Mount]
    var note: String?
    var ephemeral: Bool?
}

/// GET /v1/spaces item (adminapi.SpaceView: Space + live state).
struct SpaceView: Decodable, Identifiable, Equatable {
    let id: String
    let name: String
    let image: String?
    let limits: Limits?
    let mounts: [Mount]
    let note: String?
    let ephemeral: Bool?
    let created: Date
    let state: String
    let homeDir: String
    let sessions: Int

    var spec: SpaceSpec {
        SpaceSpec(id: id, name: name, image: image, limits: limits, mounts: mounts, note: note, ephemeral: ephemeral)
    }
    var isEphemeral: Bool { ephemeral ?? false }
}

struct GuestUser: Decodable, Identifiable, Equatable {
    let username: String
    let spaces: [String]
    let accessFrom: Date?
    let accessUntil: Date?
    let disabled: Bool
    let note: String?
    let created: Date
    let consentedAt: Date?
    let lastLogin: Date?
    let active: Bool
    var id: String { username }
}

/// auth.UserSpec (PUT /v1/users/{name}); CreateUser adds username+password.
struct UserSpec: Codable, Equatable {
    var spaces: [String]
    var accessFrom: Date?
    var accessUntil: Date?
    var disabled: Bool
    var note: String?
}

struct CreateUserRequest: Encodable {
    let username: String
    let password: String
    let spec: UserSpec

    enum CodingKeys: String, CodingKey { case username, password, spaces, accessFrom, accessUntil, disabled, note }
    func encode(to e: Encoder) throws {
        var c = e.container(keyedBy: CodingKeys.self)
        try c.encode(username, forKey: .username)
        try c.encode(password, forKey: .password)
        try c.encode(spec.spaces, forKey: .spaces)
        try c.encodeIfPresent(spec.accessFrom, forKey: .accessFrom)
        try c.encodeIfPresent(spec.accessUntil, forKey: .accessUntil)
        try c.encode(spec.disabled, forKey: .disabled)
        try c.encodeIfPresent(spec.note, forKey: .note)
    }
}

/// auth.Token (a paired owner device or a guest login).
struct DeviceToken: Decodable, Identifiable, Equatable {
    let id: String
    let label: String
    let role: String
    let user: String?
    let created: Date
    let expires: Date?
    let lastUsed: Date?
    let lastIP: String?
}

struct SessionMeta: Decodable, Equatable {
    let role: String
    let actor: String
    let tokenId: String
    let space: String?
    let ip: String?
    let started: Date
    /// In-progress recording path (space sessions, recorded owner sessions).
    let recording: String?
}

/// ptyhost.SessionInfo.
struct LiveSession: Decodable, Identifiable, Equatable {
    let id: String
    let title: String
    let cols: Int
    let rows: Int
    let meta: SessionMeta
    let idleNs: Int64
    var idle: TimeInterval { TimeInterval(idleNs) / 1e9 }
}

/// audit.Entry.
struct AuditEntry: Decodable, Identifiable, Equatable {
    let seq: UInt64
    let ts: String
    let type: String
    let actor: String?
    let role: String?
    let space: String?
    let session: String?
    let ip: String?
    let data: JSONValue?
    let prev: String
    let hash: String?
    var id: UInt64 { seq }

    var date: Date? { AdminJSON.parseDate(ts) }

    /// Path of the session recording referenced by this entry, if any.
    var recordingPath: String? {
        guard case .object(let o)? = data else { return nil }
        if case .string(let p)? = o["recording"] { return p }
        return nil
    }
}

/// Anchored chain heads vs. the local log (anchor.RemoteResult, or just
/// {ok:false, problem} when anchoring isn't configured).
struct RemoteVerify: Decodable, Equatable {
    let ok: Bool
    let anchors: Int?
    let matched: Int?
    let missing: Int?
    let mismatch: String?
    let lastAnchoredSeq: UInt64?
    let problem: String?
}

/// POST /v1/users/{name}/invite.
struct InviteResult: Decodable, Equatable {
    let url: String
    let remote: Bool
    let relayToken: String?
    let expires: Date?
}

/// One reconstructed command line (audit.Command).
struct TypedCommand: Decodable, Equatable, Hashable {
    let at: Double
    let line: String
    let edited: Bool?
    var isEdited: Bool { edited ?? false }
}

struct VerifyResult: Decodable, Equatable {
    let ok: Bool
    let entries: UInt64
    let files: Int
    let firstSeq: UInt64
    let lastSeq: UInt64
    let head: String
    let pruned: Bool
    let brokenAt: String?
    let problem: String?
    let remote: RemoteVerify?
}

/// spaces.Health.
struct PodmanHealth: Decodable, Equatable {
    let podmanPath: String
    let installed: Bool
    let version: String?
    let connection: String
    let connectionOK: Bool
    let machineRunning: Bool
    let rootful: Bool
    let spaceImage: Bool
    let sentinelImage: Bool
    let error: String?

    var ready: Bool { installed && connectionOK && spaceImage }
}

struct BuildResult: Decodable {
    let output: String?
    let error: String?
}

/// tunnel.Status.
struct RelayStatus: Decodable, Equatable {
    let enabled: Bool
    let connected: Bool
    let relayURL: String
    let hostId: String
    let clients: Int
    let since: Date?
    let lastError: String?
}

/// adminapi.Status.
struct AgentStatus: Decodable, Equatable {
    let host: String
    let port: Int
    let fingerprint: String
    let pairingCode: String
    let pairingExpires: Date?
    let relay: RelayStatus?
    let version: String
    let configDir: String
    let auditDir: String
    let signPublicKey: String?
}

struct APIErrorBody: Decodable {
    let error: String
    let errors: [FieldError]?
}

/// Arbitrary JSON (the free-form `data` of audit entries).
enum JSONValue: Codable, Equatable {
    case string(String), number(Double), bool(Bool), object([String: JSONValue]), array([JSONValue]), null

    init(from d: Decoder) throws {
        let c = try d.singleValueContainer()
        if c.decodeNil() { self = .null }
        else if let b = try? c.decode(Bool.self) { self = .bool(b) }
        else if let n = try? c.decode(Double.self) { self = .number(n) }
        else if let s = try? c.decode(String.self) { self = .string(s) }
        else if let a = try? c.decode([JSONValue].self) { self = .array(a) }
        else { self = .object(try c.decode([String: JSONValue].self)) }
    }

    func encode(to e: Encoder) throws {
        var c = e.singleValueContainer()
        switch self {
        case .string(let s): try c.encode(s)
        case .number(let n): try c.encode(n)
        case .bool(let b): try c.encode(b)
        case .object(let o): try c.encode(o)
        case .array(let a): try c.encode(a)
        case .null: try c.encodeNil()
        }
    }

    /// Compact one-line rendering for tables.
    var summary: String {
        switch self {
        case .string(let s): return s
        case .number(let n): return n == n.rounded() ? String(Int64(n)) : String(n)
        case .bool(let b): return b ? "true" : "false"
        case .null: return "null"
        case .array(let a): return "[" + a.map(\.summary).joined(separator: ", ") + "]"
        case .object(let o):
            return o.keys.sorted().map { "\($0)=\(o[$0]!.summary)" }.joined(separator: " ")
        }
    }
}

/// JSON coding matching Go's encoding/json time format (RFC 3339, with or
/// without fractional seconds).
enum AdminJSON {
    private static let fractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    private static let plain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    static func parseDate(_ s: String) -> Date? {
        // ISO8601DateFormatter handles at most millisecond precision reliably;
        // Go emits up to nanoseconds, so trim the fraction to 3 digits.
        if let dot = s.firstIndex(of: "."), let end = s[dot...].firstIndex(where: { $0 == "Z" || $0 == "+" || $0 == "-" }) {
            let frac = s[s.index(after: dot)..<end]
            let trimmed = s[..<dot] + "." + frac.prefix(3).padding(toLength: 3, withPad: "0", startingAt: 0) + s[end...]
            return fractional.date(from: String(trimmed))
        }
        return plain.date(from: s)
    }

    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.dateDecodingStrategy = .custom { dec in
            let s = try dec.singleValueContainer().decode(String.self)
            guard let date = parseDate(s) else {
                throw DecodingError.dataCorrupted(.init(codingPath: dec.codingPath, debugDescription: "bad date \(s)"))
            }
            return date
        }
        return d
    }()

    static let encoder: JSONEncoder = {
        let e = JSONEncoder()
        e.dateEncodingStrategy = .custom { date, enc in
            var c = enc.singleValueContainer()
            try c.encode(plain.string(from: date))
        }
        return e
    }()
}
