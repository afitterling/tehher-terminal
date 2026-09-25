import Foundation
import zlib

/// Minimal HTTP/1.1 client over a unix-domain socket — just enough to talk to
/// the agent's admin API (`admin.sock`). Each request opens a fresh connection
/// with `Connection: close` and reads the response to EOF, then handles
/// Content-Length / chunked bodies and gzip content encoding.
enum UnixHTTP {
    struct Response {
        let status: Int
        let headers: [String: String] // lower-cased names
        let body: Data
    }

    enum Failure: LocalizedError {
        case socketPathTooLong(String)
        case connect(String, Int32)
        case io(Int32)
        case badResponse(String)

        var errorDescription: String? {
            switch self {
            case .socketPathTooLong(let p): return "Admin socket path too long: \(p)"
            case .connect(let p, let e): return "Can't reach the agent at \(p): \(String(cString: strerror(e)))"
            case .io(let e): return "Admin socket I/O error: \(String(cString: strerror(e)))"
            case .badResponse(let why): return "Bad response from agent: \(why)"
            }
        }
    }

    /// Performs one request. Runs the blocking socket work off the caller's
    /// thread so it can be awaited from the main actor.
    static func request(socketPath: String, method: String, path: String,
                        body: Data? = nil, timeout: TimeInterval = 60) async throws -> Response {
        try await withCheckedThrowingContinuation { cont in
            DispatchQueue.global(qos: .userInitiated).async {
                do {
                    cont.resume(returning: try requestSync(socketPath: socketPath, method: method,
                                                           path: path, body: body, timeout: timeout))
                } catch {
                    cont.resume(throwing: error)
                }
            }
        }
    }

    static func requestSync(socketPath: String, method: String, path: String,
                            body: Data?, timeout: TimeInterval) throws -> Response {
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw Failure.io(errno) }
        defer { close(fd) }

        var tv = timeval(tv_sec: Int(timeout), tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        var noSigPipe: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))

        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let pathBytes = Array(socketPath.utf8)
        let capacity = MemoryLayout.size(ofValue: addr.sun_path)
        guard pathBytes.count < capacity else { throw Failure.socketPathTooLong(socketPath) }
        withUnsafeMutableBytes(of: &addr.sun_path) { raw in
            raw.copyBytes(from: pathBytes)
            raw[pathBytes.count] = 0
        }
        let len = socklen_t(MemoryLayout<sockaddr_un>.size)
        let rc = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { connect(fd, $0, len) }
        }
        guard rc == 0 else { throw Failure.connect(socketPath, errno) }

        var head = "\(method) \(path) HTTP/1.1\r\nHost: termctl-agent\r\nConnection: close\r\n"
        head += "Accept: application/json\r\nAccept-Encoding: gzip\r\n"
        if let body {
            head += "Content-Type: application/json\r\nContent-Length: \(body.count)\r\n"
        } else if method != "GET" {
            head += "Content-Length: 0\r\n"
        }
        head += "\r\n"
        var out = Data(head.utf8)
        if let body { out.append(body) }
        try writeAll(fd, out)

        var raw = Data()
        var buf = [UInt8](repeating: 0, count: 64 * 1024)
        while true {
            let n = read(fd, &buf, buf.count)
            if n < 0 {
                if errno == EINTR { continue }
                throw Failure.io(errno)
            }
            if n == 0 { break }
            raw.append(buf, count: n)
        }
        return try parse(raw)
    }

    private static func writeAll(_ fd: Int32, _ data: Data) throws {
        try data.withUnsafeBytes { (p: UnsafeRawBufferPointer) in
            var off = 0
            while off < p.count {
                let n = write(fd, p.baseAddress! + off, p.count - off)
                if n < 0 {
                    if errno == EINTR { continue }
                    throw Failure.io(errno)
                }
                off += n
            }
        }
    }

    static func parse(_ raw: Data) throws -> Response {
        let sep = Data("\r\n\r\n".utf8)
        guard let r = raw.range(of: sep) else { throw Failure.badResponse("no header terminator") }
        guard let headText = String(data: raw[..<r.lowerBound], encoding: .utf8) else {
            throw Failure.badResponse("undecodable headers")
        }
        var lines = headText.components(separatedBy: "\r\n")
        let statusLine = lines.removeFirst().split(separator: " ")
        guard statusLine.count >= 2, let status = Int(statusLine[1]) else {
            throw Failure.badResponse("bad status line")
        }
        var headers: [String: String] = [:]
        for line in lines {
            guard let colon = line.firstIndex(of: ":") else { continue }
            let name = line[..<colon].trimmingCharacters(in: .whitespaces).lowercased()
            headers[name] = line[line.index(after: colon)...].trimmingCharacters(in: .whitespaces)
        }
        var body = Data(raw[r.upperBound...])
        if headers["transfer-encoding"]?.lowercased().contains("chunked") == true {
            body = try dechunk(body)
        } else if let cl = headers["content-length"].flatMap(Int.init), cl <= body.count {
            body = body.prefix(cl)
        }
        if headers["content-encoding"]?.lowercased() == "gzip" {
            body = try gunzip(body)
        }
        return Response(status: status, headers: headers, body: body)
    }

    static func dechunk(_ data: Data) throws -> Data {
        var out = Data()
        var i = data.startIndex
        let crlf = Data("\r\n".utf8)
        while i < data.endIndex {
            guard let lineEnd = data.range(of: crlf, in: i..<data.endIndex) else {
                throw Failure.badResponse("truncated chunk header")
            }
            let sizeText = String(decoding: data[i..<lineEnd.lowerBound], as: UTF8.self)
                .split(separator: ";").first.map(String.init) ?? ""
            guard let size = Int(sizeText.trimmingCharacters(in: .whitespaces), radix: 16) else {
                throw Failure.badResponse("bad chunk size")
            }
            if size == 0 { break }
            let start = lineEnd.upperBound
            let end = start + size
            guard end <= data.endIndex else { throw Failure.badResponse("truncated chunk") }
            out.append(data[start..<end])
            i = end + 2 // skip CRLF after the chunk
        }
        return out
    }

    /// Inflates a gzip stream with zlib (windowBits 16+MAX_WBITS = gzip wrapper).
    static func gunzip(_ data: Data) throws -> Data {
        if data.isEmpty { return data }
        var stream = z_stream()
        guard inflateInit2_(&stream, 16 + MAX_WBITS, ZLIB_VERSION, Int32(MemoryLayout<z_stream>.size)) == Z_OK else {
            throw Failure.badResponse("zlib init failed")
        }
        defer { inflateEnd(&stream) }
        var out = Data()
        let chunk = 64 * 1024
        var buffer = [UInt8](repeating: 0, count: chunk)
        let input = [UInt8](data)
        var status: Int32 = Z_OK
        input.withUnsafeBufferPointer { inPtr in
            stream.next_in = UnsafeMutablePointer(mutating: inPtr.baseAddress)
            stream.avail_in = uInt(inPtr.count)
            repeat {
                buffer.withUnsafeMutableBufferPointer { outPtr in
                    stream.next_out = outPtr.baseAddress
                    stream.avail_out = uInt(chunk)
                    status = inflate(&stream, Z_NO_FLUSH)
                    let produced = chunk - Int(stream.avail_out)
                    out.append(outPtr.baseAddress!, count: produced)
                }
            } while status == Z_OK
        }
        guard status == Z_STREAM_END else { throw Failure.badResponse("gzip inflate failed (\(status))") }
        return out
    }
}
