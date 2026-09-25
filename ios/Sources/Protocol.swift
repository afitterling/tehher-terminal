import Foundation

/// Mirrors the agent's control message (specs/05-protocol.md). Optional fields
/// are omitted from JSON when nil, matching the Go `omitempty` tags.
struct ControlMsg: Codable {
    var type: String
    var token: String? = nil
    var code: String? = nil
    var serverVersion: String? = nil
    var label: String? = nil          // device name shown to the host admin
    var relayToken: String? = nil     // signed relay access token (specs/14)

    // Guest accounts (spaces).
    var username: String? = nil
    var password: String? = nil
    var role: String? = nil           // "owner" | "guest"
    var spaces: [SpaceInfo]? = nil
    var notice: String? = nil         // recording notice a guest must accept
    var needsConsent: Bool? = nil

    var id: String? = nil
    var cols: Int? = nil
    var rows: Int? = nil
    var cmd: String? = nil            // owner only; ignored for guests
    var space: String? = nil          // space to open (guests: required; owners: optional)
    var cwd: String? = nil            // owner: start folder, must be in the host's allowed folders
    var exitCode: Int? = nil
    var reason: String? = nil         // session_closed: why the agent ended it
    var sessions: [SessionInfo]? = nil
    var message: String? = nil
}

struct SessionInfo: Codable, Identifiable, Hashable {
    var id: String
    var title: String
    var cols: Int? = nil
    var rows: Int? = nil
    var space: String? = nil
}

/// A space (Podman sandbox) a guest may open sessions in.
struct SpaceInfo: Codable, Identifiable, Hashable {
    var id: String
    var name: String
}

/// Binary PTY frame helpers: [1-byte idLen][id bytes][payload].
enum Frame {
    static func encodeData(id: String, _ payload: [UInt8]) -> Data {
        let idBytes = Array(id.utf8)
        var out = Data()
        out.append(UInt8(idBytes.count))
        out.append(contentsOf: idBytes)
        out.append(contentsOf: payload)
        return out
    }

    static func decodeData(_ data: Data) -> (id: String, payload: [UInt8])? {
        let bytes = [UInt8](data)
        guard let first = bytes.first else { return nil }
        let n = Int(first)
        guard bytes.count >= 1 + n else { return nil }
        let id = String(decoding: bytes[1 ..< 1 + n], as: UTF8.self)
        let payload = Array(bytes[(1 + n)...])
        return (id, payload)
    }
}
