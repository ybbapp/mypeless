import Foundation

// MARK: - Watch Face Style & Accent

public enum WatchFaceStyle: String, Codable, CaseIterable, Identifiable, Equatable, Sendable {
    case modular
    case ultra
    case minimal

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .modular: return "模块专业"
        case .ultra: return "模块化 Ultra"
        case .minimal: return "极简大字"
        }
    }

    public var subtitle: String {
        switch self {
        case .modular: return "宽信息卡与底部三仪表"
        case .ultra: return "精致刻度环与超大数字"
        case .minimal: return "居中大时间与极简双胶囊"
        }
    }
}

public enum WatchFaceAccent: String, Codable, CaseIterable, Identifiable, Equatable, Sendable {
    case mint
    case indigo
    case ultraOrange
    case amber
    case classic

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .mint: return "薄荷青"
        case .indigo: return "极光蓝"
        case .ultraOrange: return "国际橙"
        case .amber: return "琥珀金"
        case .classic: return "经典纯白"
        }
    }

    public var rgb: (red: Double, green: Double, blue: Double) {
        switch self {
        case .mint: return (0.22, 0.90, 0.72)
        case .indigo: return (0.44, 0.58, 1.00)
        case .ultraOrange: return (1.00, 0.37, 0.14)
        case .amber: return (1.00, 0.75, 0.18)
        case .classic: return (0.96, 0.96, 0.98)
        }
    }
}

// MARK: - Complication Slots

public enum MiddleComplicationSlot: String, Codable, CaseIterable, Identifiable, Equatable, Sendable {
    case macAndRecent
    case todayActivity
    case weekCalendar
    case timerQuick

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .macAndRecent: return "Mac 与最近听写"
        case .todayActivity: return "今日活跃图"
        case .weekCalendar: return "本周日历与农历"
        case .timerQuick: return "专注倒计时"
        }
    }

    public var systemImage: String {
        switch self {
        case .macAndRecent: return "laptopcomputer"
        case .todayActivity: return "chart.bar.fill"
        case .weekCalendar: return "calendar"
        case .timerQuick: return "timer"
        }
    }
}

public enum CircularComplicationSlot: String, Codable, CaseIterable, Identifiable, Equatable, Sendable {
    case battery
    case mic
    case mac
    case todayCount
    case timer
    case calendar
    case seconds
    case worldClock

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .battery: return "手表电量"
        case .mic: return "一键听写"
        case .mac: return "Mac 状态"
        case .todayCount: return "今日听写"
        case .timer: return "倒计时"
        case .calendar: return "日期"
        case .seconds: return "秒表"
        case .worldClock: return "世界时钟"
        }
    }

    public var systemImage: String {
        switch self {
        case .battery: return "bolt.fill"
        case .mic: return "mic.fill"
        case .mac: return "laptopcomputer"
        case .todayCount: return "waveform"
        case .timer: return "timer"
        case .calendar: return "calendar"
        case .seconds: return "stopwatch"
        case .worldClock: return "globe"
        }
    }
}

// MARK: - World Clock

public enum WorldClockCity: String, Codable, CaseIterable, Identifiable, Equatable, Sendable {
    case utc
    case nyc
    case tyo
    case ldn
    case sfo

    public var id: String { rawValue }

    public var code: String {
        switch self {
        case .utc: return "UTC"
        case .nyc: return "NYC"
        case .tyo: return "TYO"
        case .ldn: return "LDN"
        case .sfo: return "SFO"
        }
    }

    public var shortChineseName: String {
        switch self {
        case .utc: return "世界"
        case .nyc: return "纽约"
        case .tyo: return "东京"
        case .ldn: return "伦敦"
        case .sfo: return "湾区"
        }
    }

    public var displayName: String {
        switch self {
        case .utc: return "协调世界时 (UTC)"
        case .nyc: return "纽约 (NYC)"
        case .tyo: return "东京 (TYO)"
        case .ldn: return "伦敦 (LDN)"
        case .sfo: return "旧金山 (SFO)"
        }
    }

    public var timeZoneIdentifier: String {
        switch self {
        case .utc: return "UTC"
        case .nyc: return "America/New_York"
        case .tyo: return "Asia/Tokyo"
        case .ldn: return "Europe/London"
        case .sfo: return "America/Los_Angeles"
        }
    }

    public var timeZone: TimeZone {
        TimeZone(identifier: timeZoneIdentifier) ?? TimeZone(secondsFromGMT: 0)!
    }

    public func formattedTime(at date: Date) -> String {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = timeZone
        let comps = calendar.dateComponents([.hour, .minute], from: date)
        let hour = comps.hour ?? 0
        let minute = comps.minute ?? 0
        return String(format: "%02d:%02d", hour, minute)
    }

    public func dayProgress(at date: Date) -> Double {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = timeZone
        let comps = calendar.dateComponents([.hour, .minute], from: date)
        let totalMinutes = (comps.hour ?? 0) * 60 + (comps.minute ?? 0)
        return min(1.0, max(0.0, Double(totalMinutes) / 1440.0))
    }

    public func hourOffsetString(relativeTo localTimeZone: TimeZone = .current, at date: Date = Date()) -> String {
        let diffSeconds = timeZone.secondsFromGMT(for: date) - localTimeZone.secondsFromGMT(for: date)
        let diffHours = diffSeconds / 3600
        if diffHours == 0 { return "0H" }
        return diffHours > 0 ? "+\(diffHours)H" : "\(diffHours)H"
    }
}

// MARK: - Watch Face Config

public struct WatchFaceConfig: Codable, Equatable, Sendable {
    public static let storageKey = "watch.faceConfig.v1"
    public static let `default` = WatchFaceConfig()

    public var style: WatchFaceStyle
    public var accent: WatchFaceAccent
    public var middleSlot: MiddleComplicationSlot
    public var bottomLeft: CircularComplicationSlot
    public var bottomCenter: CircularComplicationSlot
    public var bottomRight: CircularComplicationSlot
    public var worldClockCity: WorldClockCity

    public init(
        style: WatchFaceStyle = .modular,
        accent: WatchFaceAccent = .mint,
        middleSlot: MiddleComplicationSlot = .macAndRecent,
        bottomLeft: CircularComplicationSlot = .battery,
        bottomCenter: CircularComplicationSlot = .mic,
        bottomRight: CircularComplicationSlot = .todayCount,
        worldClockCity: WorldClockCity = .utc
    ) {
        self.style = style
        self.accent = accent
        self.middleSlot = middleSlot
        self.bottomLeft = bottomLeft
        self.bottomCenter = bottomCenter
        self.bottomRight = bottomRight
        self.worldClockCity = worldClockCity
    }

    private enum CodingKeys: String, CodingKey {
        case style
        case accent
        case middleSlot
        case bottomLeft
        case bottomCenter
        case bottomRight
        case worldClockCity
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.style = try container.decodeIfPresent(WatchFaceStyle.self, forKey: .style) ?? .modular
        self.accent = try container.decodeIfPresent(WatchFaceAccent.self, forKey: .accent) ?? .mint
        self.middleSlot = try container.decodeIfPresent(MiddleComplicationSlot.self, forKey: .middleSlot) ?? .macAndRecent
        self.bottomLeft = try container.decodeIfPresent(CircularComplicationSlot.self, forKey: .bottomLeft) ?? .battery
        self.bottomCenter = try container.decodeIfPresent(CircularComplicationSlot.self, forKey: .bottomCenter) ?? .mic
        self.bottomRight = try container.decodeIfPresent(CircularComplicationSlot.self, forKey: .bottomRight) ?? .todayCount
        self.worldClockCity = try container.decodeIfPresent(WorldClockCity.self, forKey: .worldClockCity) ?? .utc
    }

    public static func load(from defaults: UserDefaults = .standard) -> WatchFaceConfig {
        guard let data = defaults.data(forKey: storageKey),
              let decoded = try? JSONDecoder().decode(WatchFaceConfig.self, from: data) else {
            return .default
        }
        return decoded
    }

    public func save(to defaults: UserDefaults = .standard) {
        if let data = try? JSONEncoder().encode(self) {
            defaults.set(data, forKey: Self.storageKey)
        }
    }
}

// MARK: - Daily Dictation Stats

public struct WatchDailyStats: Codable, Equatable, Sendable {
    public static let storageKey = "watch.dailyStats.v1"

    public var dayKey: String
    public var count: Int
    public var chars: Int
    public var hourlyBuckets: [Int]
    public var lastText: String
    public var lastAt: Date?

    public init(
        dayKey: String = WatchDailyStats.dayKey(for: Date()),
        count: Int = 0,
        chars: Int = 0,
        hourlyBuckets: [Int] = Array(repeating: 0, count: 24),
        lastText: String = "",
        lastAt: Date? = nil
    ) {
        self.dayKey = dayKey
        self.count = max(0, count)
        self.chars = max(0, chars)
        self.hourlyBuckets = Self.normalizeBuckets(hourlyBuckets)
        self.lastText = lastText
        self.lastAt = lastAt
    }

    public static func dayKey(for date: Date, calendar: Calendar = .current) -> String {
        let comps = calendar.dateComponents([.year, .month, .day], from: date)
        let year = comps.year ?? 1970
        let month = comps.month ?? 1
        let day = comps.day ?? 1
        return String(format: "%04d-%02d-%02d", year, month, day)
    }

    public static func previewText(_ raw: String, maxLength: Int = 18) -> String {
        let collapsed = raw
            .replacingOccurrences(of: "\r\n", with: " ")
            .replacingOccurrences(of: "\n", with: " ")
            .replacingOccurrences(of: "\t", with: " ")
            .split(whereSeparator: { $0.isWhitespace })
            .joined(separator: " ")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        guard maxLength > 0, collapsed.count > maxLength else {
            return collapsed
        }
        let prefix = collapsed.prefix(max(1, maxLength - 1))
        return "\(prefix)…"
    }

    @discardableResult
    public mutating func resetIfNeeded(for date: Date, calendar: Calendar = .current) -> Bool {
        let todayKey = Self.dayKey(for: date, calendar: calendar)
        guard dayKey != todayKey else {
            hourlyBuckets = Self.normalizeBuckets(hourlyBuckets)
            return false
        }
        dayKey = todayKey
        count = 0
        chars = 0
        hourlyBuckets = Array(repeating: 0, count: 24)
        lastText = ""
        lastAt = nil
        return true
    }

    public func normalized(for date: Date, calendar: Calendar = .current) -> WatchDailyStats {
        var copy = self
        copy.resetIfNeeded(for: date, calendar: calendar)
        return copy
    }

    public mutating func record(text: String, at date: Date = Date(), calendar: Calendar = .current) {
        resetIfNeeded(for: date, calendar: calendar)
        let trimmed = Self.previewText(text, maxLength: 1000)
        count += 1
        chars += trimmed.count
        let hour = min(23, max(0, calendar.component(.hour, from: date)))
        hourlyBuckets[hour] += 1
        if !trimmed.isEmpty {
            lastText = Self.previewText(trimmed, maxLength: 48)
        }
        lastAt = date
    }

    /// Aggregates 24 hourly buckets into 12 two-hour segments for compact watch charts.
    public func twelveSegmentActivity() -> [Int] {
        let normalized = Self.normalizeBuckets(hourlyBuckets)
        var segments: [Int] = []
        segments.reserveCapacity(12)
        for index in stride(from: 0, to: 24, by: 2) {
            segments.append(normalized[index] + normalized[index + 1])
        }
        return segments
    }

    public func goalProgress(dailyGoal: Int = 20) -> Double {
        guard dailyGoal > 0 else { return 0 }
        return min(1.0, max(0.0, Double(count) / Double(dailyGoal)))
    }

    public static func load(
        from defaults: UserDefaults = .standard,
        now: Date = Date(),
        calendar: Calendar = .current
    ) -> WatchDailyStats {
        guard let data = defaults.data(forKey: storageKey),
              var decoded = try? JSONDecoder().decode(WatchDailyStats.self, from: data) else {
            return WatchDailyStats(dayKey: dayKey(for: now, calendar: calendar))
        }
        decoded.resetIfNeeded(for: now, calendar: calendar)
        return decoded
    }

    public func save(to defaults: UserDefaults = .standard) {
        if let data = try? JSONEncoder().encode(self) {
            defaults.set(data, forKey: Self.storageKey)
        }
    }

    private static func normalizeBuckets(_ raw: [Int]) -> [Int] {
        if raw.count == 24 {
            return raw.map { max(0, $0) }
        }
        var result = Array(repeating: 0, count: 24)
        for i in 0..<min(24, raw.count) {
            result[i] = max(0, raw[i])
        }
        return result
    }
}

// MARK: - Chinese Lunar Calendar & Week Helpers

public struct WeekDayItem: Equatable, Sendable, Identifiable {
    public let id: Int
    public let weekdaySymbol: String
    public let dayNumber: Int
    public let isToday: Bool

    public init(id: Int, weekdaySymbol: String, dayNumber: Int, isToday: Bool) {
        self.id = id
        self.weekdaySymbol = weekdaySymbol
        self.dayNumber = dayNumber
        self.isToday = isToday
    }
}

public enum WatchLunarCalendar {
    private static let monthNames = [
        "正月", "二月", "三月", "四月", "五月", "六月",
        "七月", "八月", "九月", "十月", "冬月", "腊月",
    ]

    private static let dayNames = [
        "初一", "初二", "初三", "初四", "初五", "初六", "初七", "初八", "初九", "初十",
        "十一", "十二", "十三", "十四", "十五", "十六", "十七", "十八", "十九", "二十",
        "廿一", "廿二", "廿三", "廿四", "廿五", "廿六", "廿七", "廿八", "廿九", "三十",
    ]

    private static let mondayFirstSymbols = ["一", "二", "三", "四", "五", "六", "日"]

    /// Formats Chinese lunar month + day, e.g. "冬月廿二", "腊月初八", "闰二月初五".
    public static func lunarDateString(for date: Date, timeZone: TimeZone = .current) -> String {
        var chineseCalendar = Calendar(identifier: .chinese)
        chineseCalendar.timeZone = timeZone
        let comps = chineseCalendar.dateComponents([.month, .day, .isLeapMonth], from: date)
        guard let month = comps.month, (1...12).contains(month),
              let day = comps.day, (1...30).contains(day) else {
            return ""
        }
        let leapPrefix = (comps.isLeapMonth == true) ? "闰" : ""
        return "\(leapPrefix)\(monthNames[month - 1])\(dayNames[day - 1])"
    }

    /// Returns 7 items from Monday to Sunday for the week containing `date`.
    public static func currentWeekDays(for date: Date, calendar baseCalendar: Calendar = .current) -> [WeekDayItem] {
        var calendar = baseCalendar
        calendar.firstWeekday = 2 // Monday
        let startOfToday = calendar.startOfDay(for: date)
        let weekday = calendar.component(.weekday, from: startOfToday)
        // Map Sun(1)->6, Mon(2)->0, Tue(3)->1, ..., Sat(7)->5
        let offsetFromMonday = (weekday + 5) % 7
        guard let monday = calendar.date(byAdding: .day, value: -offsetFromMonday, to: startOfToday) else {
            return []
        }
        return (0..<7).compactMap { index in
            guard let dayDate = calendar.date(byAdding: .day, value: index, to: monday) else {
                return nil
            }
            let dayNum = calendar.component(.day, from: dayDate)
            let isToday = calendar.isDate(dayDate, inSameDayAs: startOfToday)
            return WeekDayItem(
                id: index,
                weekdaySymbol: mondayFirstSymbols[index],
                dayNumber: dayNum,
                isToday: isToday
            )
        }
    }

    /// Returns fraction of current month elapsed (1...daysInMonth mapped to 0...1).
    public static func monthProgress(for date: Date, calendar: Calendar = .current) -> Double {
        let day = calendar.component(.day, from: date)
        let range = calendar.range(of: .day, in: .month, for: date)
        let totalDays = max(1, range?.count ?? 30)
        return min(1.0, max(0.0, Double(day) / Double(totalDays)))
    }
}

// MARK: - Countdown / Pomodoro Timer

public struct WatchCountdownTimer: Codable, Equatable, Sendable {
    public static let storageKey = "watch.countdownTimer.v1"

    public enum State: String, Codable, Equatable, Sendable {
        case idle
        case running
        case paused
        case finished
    }

    public private(set) var totalDuration: TimeInterval
    public private(set) var state: State
    public private(set) var targetEndDate: Date?
    public private(set) var pausedRemaining: TimeInterval
    public private(set) var hasNotifiedCompletion: Bool

    public init(
        totalDuration: TimeInterval = 0,
        state: State = .idle,
        targetEndDate: Date? = nil,
        pausedRemaining: TimeInterval = 0,
        hasNotifiedCompletion: Bool = false
    ) {
        self.totalDuration = max(0, totalDuration)
        self.state = state
        self.targetEndDate = targetEndDate
        self.pausedRemaining = max(0, pausedRemaining)
        self.hasNotifiedCompletion = hasNotifiedCompletion
    }

    public var isActive: Bool {
        state == .running || state == .paused
    }

    public mutating func start(minutes: Int, at now: Date = Date()) {
        start(seconds: TimeInterval(max(1, minutes) * 60), at: now)
    }

    public mutating func start(seconds: TimeInterval, at now: Date = Date()) {
        let duration = max(1, seconds)
        totalDuration = duration
        state = .running
        targetEndDate = now.addingTimeInterval(duration)
        pausedRemaining = duration
        hasNotifiedCompletion = false
    }

    public mutating func pause(at now: Date = Date()) {
        guard state == .running else { return }
        let rem = remaining(at: now)
        if rem <= 0 {
            state = .finished
            pausedRemaining = 0
            targetEndDate = nil
            return
        }
        pausedRemaining = rem
        targetEndDate = nil
        state = .paused
    }

    public mutating func resume(at now: Date = Date()) {
        guard state == .paused else { return }
        guard pausedRemaining > 0 else {
            state = .finished
            targetEndDate = nil
            return
        }
        targetEndDate = now.addingTimeInterval(pausedRemaining)
        state = .running
    }

    public mutating func reset() {
        totalDuration = 0
        state = .idle
        targetEndDate = nil
        pausedRemaining = 0
        hasNotifiedCompletion = false
    }

    public func remaining(at now: Date = Date()) -> TimeInterval {
        switch state {
        case .idle, .finished:
            return 0
        case .paused:
            return max(0, pausedRemaining)
        case .running:
            guard let targetEndDate else { return 0 }
            return max(0, targetEndDate.timeIntervalSince(now))
        }
    }

    /// Remaining fraction in 0...1 (1.0 right after start, 0.0 when done or idle).
    public func progress(at now: Date = Date()) -> Double {
        guard totalDuration > 0 else { return 0 }
        return min(1.0, max(0.0, remaining(at: now) / totalDuration))
    }

    /// Checks whether a running timer has reached zero. Returns true exactly once when completing.
    @discardableResult
    public mutating func checkCompletion(at now: Date = Date()) -> Bool {
        guard state == .running else { return false }
        if remaining(at: now) <= 0 {
            state = .finished
            targetEndDate = nil
            pausedRemaining = 0
            if !hasNotifiedCompletion {
                hasNotifiedCompletion = true
                return true
            }
        }
        return false
    }

    public func formattedRemaining(at now: Date = Date()) -> String {
        let secs = Int(ceil(remaining(at: now)))
        let minutes = secs / 60
        let remainder = secs % 60
        return String(format: "%02d:%02d", minutes, remainder)
    }

    public func compactRemaining(at now: Date = Date()) -> String {
        let secs = Int(ceil(remaining(at: now)))
        if secs <= 0 {
            return "5m"
        }
        if secs < 60 {
            return "\(secs)s"
        }
        let minutes = secs / 60
        let remainder = secs % 60
        if minutes >= 10 {
            return "\(minutes)m"
        }
        return String(format: "%d:%02d", minutes, remainder)
    }

    public static func load(from defaults: UserDefaults = .standard) -> WatchCountdownTimer {
        guard let data = defaults.data(forKey: storageKey),
              let decoded = try? JSONDecoder().decode(WatchCountdownTimer.self, from: data) else {
            return WatchCountdownTimer()
        }
        return decoded
    }

    public func save(to defaults: UserDefaults = .standard) {
        if let data = try? JSONEncoder().encode(self) {
            defaults.set(data, forKey: Self.storageKey)
        }
    }
}
