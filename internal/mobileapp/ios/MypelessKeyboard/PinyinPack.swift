import Foundation

extension MPYFile {
    func find(_ text: String) throws -> Word? {
        var low = 0, high = words
        while low < high {
            let mid = (low + high) / 2
            let item = try word(mid)
            if item.text.utf8.elementsEqual(text.utf8) { return item }
            if item.text.utf8.lexicographicallyPrecedes(text.utf8) { low = mid + 1 }
            else { high = mid }
        }
        return nil
    }

    func next(_ text: String, _ k: Int = 16) throws -> [(Word, Int)] {
        guard k > 0, let source = try find(text) else { return [] }
        return try successors(source.id).prefix(min(k, 16)).map { (try word($0.0), $0.1) }
    }

    struct Matches {
        var exact = [Word]()
        var completions = [Word]()
        var hasPrefix = false
    }

    func lookup(_ raw: String, short: Bool, complete: Bool, limit: Int) throws -> Matches {
        func bound(_ keyText: String, upper: Bool = false, from: Int = 0) throws -> Int {
            var low = from, high = readings
            while low < high {
                let mid = (low + high) / 2
                let value = try key(indexed(mid, short), short)
                if value < keyText || (upper && value == keyText) { low = mid + 1 }
                else { high = mid }
            }
            return low
        }
        let start = try bound(raw)
        guard start < readings, try key(indexed(start, short), short).hasPrefix(raw) else { return Matches() }
        let end = try bound(raw, upper: true, from: start)
        var result = Matches(hasPrefix: true)
        result.exact = try top(start..<end, short, limit)
        if complete {
            let stop = try bound(raw + "{", from: end)
            result.completions = try top(end..<stop, short, limit)
        }
        return result
    }

    private func top(_ range: Range<Int>, _ short: Bool, _ limit: Int) throws -> [Word] {
        // A block's best row bounds every unexpanded match in it.
        var queue = [(rank: Rank, start: Int)]()
        func enqueue(_ rank: Rank, _ start: Int) {
            var child = queue.count
            queue.append((rank, start))
            while child > 0 {
                let parent = (child - 1) / 2
                if queue[parent].rank >= rank { break }
                queue.swapAt(parent, child)
                child = parent
            }
        }
        func pop() -> (Rank, Int)? {
            guard let best = queue.first else { return nil }
            queue.swapAt(0, queue.count - 1)
            queue.removeLast()
            var parent = 0
            while parent * 2 + 1 < queue.count {
                var child = parent * 2 + 1
                if child + 1 < queue.count && queue[child + 1].rank > queue[child].rank { child += 1 }
                if queue[parent].rank >= queue[child].rank { break }
                queue.swapAt(parent, child)
                parent = child
            }
            return best
        }
        var winners = [Rank]()
        func scan(_ rows: Range<Int>) throws {
            for i in rows {
                let value = try rank(indexed(i, short))
                if winners.count == limit, let worst = winners.last, value <= worst { continue }
                if let existing = winners.firstIndex(where: { $0.2 == value.2 }) {
                    if winners[existing] >= value { continue }
                    winners.remove(at: existing)
                }
                let slot = winners.firstIndex { value > $0 } ?? winners.count
                winners.insert(value, at: slot)
                if winners.count > limit { winners.removeLast() }
            }
        }
        var start = range.lowerBound
        while start < range.upperBound {
            try Task.checkCancellation()
            let stop = min((start / 256 + 1) * 256, readings)
            if start % 256 == 0 && stop <= range.upperBound {
                enqueue(try rank(indexed(start, short, best: true)), start)
            } else {
                try scan(start..<min(stop, range.upperBound))
            }
            start = stop
        }
        while let (best, first) = pop() {
            if winners.count == limit, let worst = winners.last, best <= worst { break }
            try Task.checkCancellation()
            try scan(first..<min(first + 256, readings))
        }
        return try winners.map { try word(-$0.2) }
    }
}
