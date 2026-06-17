import Foundation

/// Mirrors the agent's control message (specs/05-protocol.md). Optional fields
/// are omitted from JSON when nil, matching the Go `omitempty` tags.
struct ControlMsg: Codable {
    var type: String
    var token: String? = nil
    var code: String? = nil
    var serverVersion: String? = nil
    var id: String? = nil
    var cols: Int? = nil
    var rows: Int? = nil
    var cmd: String? = nil
    var exitCode: Int? = nil
    var sessions: [SessionInfo]? = nil
    var message: String? = nil
}

struct SessionInfo: Codable, Identifiable, Hashable {
    var id: String
    var title: String
    var cols: Int
    var rows: Int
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
