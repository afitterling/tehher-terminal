import Foundation

/// Frame format of the termctl relay (sst/relay/src/relay.ts), client side.
///
///   client -> relay  "d<seq> <base64>"  data (seq starts at 1, +1 per frame)
///                    "p"                keepalive (API Gateway drops idle
///                                       connections after 10 minutes)
///   relay -> client  "d<seq> <base64>"  data from the agent
///                    "c"                the agent side closed
///
/// API Gateway runs one Lambda per message concurrently, so frames can arrive
/// out of order; `RelayReorder` puts them back in sequence.
enum RelayFrame {
    /// Raw payload per frame, keeping each frame under API Gateway's 32 KB
    /// frame limit after base64.
    static let chunkSize = 16 * 1024

    enum Incoming: Equatable {
        case data(seq: UInt64, payload: Data)
        case closed
        case ignored
    }

    static func encodeData(seq: UInt64, _ payload: Data) -> String {
        "d\(seq) " + payload.base64EncodedString()
    }

    static func parse(_ text: String) -> Incoming {
        guard let first = text.first else { return .ignored }
        switch first {
        case "c":
            return .closed
        case "d":
            let body = text.dropFirst()
            guard let space = body.firstIndex(of: " "),
                  let seq = UInt64(body[body.startIndex ..< space]),
                  let payload = Data(base64Encoded: String(body[body.index(after: space)...]))
            else { return .ignored }
            return .data(seq: seq, payload: payload)
        default:
            return .ignored
        }
    }
}

/// Releases relay frames in sequence order (starting at 1).
struct RelayReorder {
    private(set) var next: UInt64 = 1
    private var pending: [UInt64: Data] = [:]

    /// Frames held back waiting for a gap before the stream is declared broken.
    static let maxPending = 512

    /// Adds frame `seq`; returns the bytes now deliverable in order, or nil if
    /// the stream is broken (replayed/duplicate seq or too many gaps).
    mutating func add(seq: UInt64, _ payload: Data) -> Data? {
        guard seq >= next, pending[seq] == nil else { return nil }
        pending[seq] = payload
        guard pending.count <= Self.maxPending else { return nil }
        var out = Data()
        while let chunk = pending.removeValue(forKey: next) {
            out.append(chunk)
            next += 1
        }
        return out
    }
}

/// Minimal RFC 6455 client codec, used inside the relayed TLS stream where
/// URLSession/Network.framework WebSockets can't be layered.
struct WSCodec {
    enum Opcode: UInt8 {
        case continuation = 0x0, text = 0x1, binary = 0x2, close = 0x8, ping = 0x9, pong = 0xA
    }

    struct Message: Equatable {
        var opcode: Opcode
        var payload: Data
    }

    enum CodecError: Error { case protocolError(String) }

    private var buffer = Data()
    private var fragments = Data()
    private var fragmentOpcode: Opcode?

    /// Encodes one client frame (always masked, FIN set).
    static func encode(_ opcode: Opcode, _ payload: Data, mask: [UInt8]? = nil) -> Data {
        var out = Data([0x80 | opcode.rawValue])
        let n = payload.count
        if n < 126 {
            out.append(0x80 | UInt8(n))
        } else if n <= 0xFFFF {
            out.append(0x80 | 126)
            out.append(UInt8(n >> 8)); out.append(UInt8(n & 0xFF))
        } else {
            out.append(0x80 | 127)
            for shift in stride(from: 56, through: 0, by: -8) { out.append(UInt8((UInt64(n) >> UInt64(shift)) & 0xFF)) }
        }
        let key = mask ?? (0 ..< 4).map { _ in UInt8.random(in: 0 ... 255) }
        out.append(contentsOf: key)
        var masked = [UInt8](payload)
        for i in masked.indices { masked[i] ^= key[i & 3] }
        out.append(contentsOf: masked)
        return out
    }

    /// Feeds received bytes; returns complete messages (control frames are
    /// returned as-is, data frames reassembled from fragments).
    mutating func feed(_ data: Data) throws -> [Message] {
        buffer.append(data)
        var out: [Message] = []
        while true {
            let b = [UInt8](buffer.prefix(14))
            guard b.count >= 2 else { break }
            let fin = b[0] & 0x80 != 0
            guard let opcode = Opcode(rawValue: b[0] & 0x0F) else {
                throw CodecError.protocolError("bad opcode")
            }
            let masked = b[1] & 0x80 != 0
            var len = UInt64(b[1] & 0x7F)
            var header = 2
            if len == 126 {
                guard b.count >= 4 else { break }
                len = UInt64(b[2]) << 8 | UInt64(b[3]); header = 4
            } else if len == 127 {
                guard b.count >= 10 else { break }
                len = (2 ..< 10).reduce(UInt64(0)) { $0 << 8 | UInt64(b[$1]) }; header = 10
            }
            guard len < 16 << 20 else { throw CodecError.protocolError("frame too large") }
            let maskLen = masked ? 4 : 0
            let total = header + maskLen + Int(len)
            guard buffer.count >= total else { break }
            let start = buffer.startIndex
            var payload = [UInt8](buffer[(start + header + maskLen) ..< (start + total)])
            if masked {
                let key = [UInt8](buffer[(start + header) ..< (start + header + 4)])
                for i in payload.indices { payload[i] ^= key[i & 3] }
            }
            buffer.removeFirst(total)

            switch opcode {
            case .close, .ping, .pong:
                out.append(Message(opcode: opcode, payload: Data(payload)))
            case .text, .binary:
                if fin {
                    out.append(Message(opcode: opcode, payload: Data(payload)))
                } else {
                    fragmentOpcode = opcode
                    fragments = Data(payload)
                }
            case .continuation:
                guard let op = fragmentOpcode else { throw CodecError.protocolError("stray continuation") }
                fragments.append(contentsOf: payload)
                if fin {
                    out.append(Message(opcode: op, payload: fragments))
                    fragments = Data(); fragmentOpcode = nil
                }
            }
        }
        return out
    }
}
