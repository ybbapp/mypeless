import Foundation
import Testing
@testable import MypelessWatchCore

@Suite("WatchFaceConfig & Persistence")
struct WatchFaceConfigTests {
    @Test("默认表盘配置与各枚举值有效")
    func defaultsAndEnumMetadata() {
        let config = WatchFaceConfig.default
        #expect(config.style == .modular)
        #expect(config.accent == .mint)
        #expect(config.middleSlot == .macAndRecent)
        #expect(config.bottomLeft == .battery)
        #expect(config.bottomCenter == .mic)
        #expect(config.bottomRight == .todayCount)
        #expect(config.worldClockCity == .utc)

        #expect(WatchFaceStyle.allCases.count == 3)
        #expect(WatchFaceAccent.allCases.count == 5)
        #expect(MiddleComplicationSlot.allCases.count == 4)
        #expect(CircularComplicationSlot.allCases.count == 8)
        #expect(WorldClockCity.allCases.count == 5)

        for accent in WatchFaceAccent.allCases {
            #expect(!accent.displayName.isEmpty)
            #expect((0.0...1.0).contains(accent.rgb.red))
            #expect((0.0...1.0).contains(accent.rgb.green))
            #expect((0.0...1.0).contains(accent.rgb.blue))
        }
    }

    @Test("表盘配置支持 JSON 编解码、缺省字段兼容与 UserDefaults 持久化")
    func configCodableAndPersistence() throws {
        let suiteName = "WatchFaceConfigTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let custom = WatchFaceConfig(
            style: .ultra,
            accent: .ultraOrange,
            middleSlot: .todayActivity,
            bottomLeft: .mac,
            bottomCenter: .timer,
            bottomRight: .worldClock,
            worldClockCity: .tyo
        )
        custom.save(to: defaults)
        let loaded = WatchFaceConfig.load(from: defaults)
        #expect(loaded == custom)

        // Partial JSON gracefully falls back to defaults for omitted fields.
        let partialJSON = Data(#"{"style":"minimal","accent":"amber"}"#.utf8)
        let partial = try JSONDecoder().decode(WatchFaceConfig.self, from: partialJSON)
        #expect(partial.style == .minimal)
        #expect(partial.accent == .amber)
        #expect(partial.middleSlot == .macAndRecent)
        #expect(partial.bottomLeft == .battery)
        #expect(partial.bottomCenter == .mic)
        #expect(partial.bottomRight == .todayCount)
        #expect(partial.worldClockCity == .utc)
    }
}

@Suite("WatchDailyStats")
struct WatchDailyStatsTests {
    private func makeUTCDate(year: Int, month: Int, day: Int, hour: Int, minute: Int = 0) -> Date {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        return calendar.date(from: DateComponents(year: year, month: month, day: day, hour: hour, minute: minute))!
    }

    private var utcCalendar: Calendar {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        return calendar
    }

    @Test("听写统计累计次数、字数、小时分布、12 段活跃图与跨日自动清零")
    func statsRecordingAndDailyRollover() {
        let day1Morning = makeUTCDate(year: 2026, month: 6, day: 10, hour: 9, minute: 15)
        let day1Evening = makeUTCDate(year: 2026, month: 6, day: 10, hour: 21, minute: 40)
        let day2Morning = makeUTCDate(year: 2026, month: 6, day: 11, hour: 8, minute: 0)

        var stats = WatchDailyStats(dayKey: WatchDailyStats.dayKey(for: day1Morning, calendar: utcCalendar))
        stats.record(text: "你好世界", at: day1Morning, calendar: utcCalendar)
        stats.record(text: "今天天气真不错，\n一起写代码吧！", at: day1Evening, calendar: utcCalendar)

        #expect(stats.dayKey == "2026-06-10")
        #expect(stats.count == 2)
        #expect(stats.chars == 4 + 16)
        #expect(stats.hourlyBuckets[9] == 1)
        #expect(stats.hourlyBuckets[21] == 1)
        #expect(stats.lastText == "今天天气真不错， 一起写代码吧！")
        #expect(stats.lastAt == day1Evening)

        let segments = stats.twelveSegmentActivity()
        #expect(segments.count == 12)
        #expect(segments[4] == 1) // hours 8-9
        #expect(segments[10] == 1) // hours 20-21
        #expect(segments.reduce(0, +) == 2)

        #expect(abs(stats.goalProgress(dailyGoal: 20) - 0.1) < 0.0001)

        // Crossing into the next day resets counters automatically.
        let normalizedNextDay = stats.normalized(for: day2Morning, calendar: utcCalendar)
        #expect(normalizedNextDay.dayKey == "2026-06-11")
        #expect(normalizedNextDay.count == 0)
        #expect(normalizedNextDay.chars == 0)
        #expect(normalizedNextDay.lastText.isEmpty)
        #expect(normalizedNextDay.lastAt == nil)
        #expect(normalizedNextDay.hourlyBuckets.allSatisfy { $0 == 0 })

        // Recording on next day also triggers reset before adding new entry.
        stats.record(text: "早安", at: day2Morning, calendar: utcCalendar)
        #expect(stats.dayKey == "2026-06-11")
        #expect(stats.count == 1)
        #expect(stats.chars == 2)
        #expect(stats.hourlyBuckets[8] == 1)
        #expect(stats.hourlyBuckets[9] == 0)
    }

    @Test("摘要预览折叠换行并按上限截断，UserDefaults 跨日加载自动重置")
    func previewTruncationAndPersistence() {
        let longText = "这是一段超过十八个字用于测试手表成功页单行预览截断效果的文本"
        let preview = WatchDailyStats.previewText(longText, maxLength: 18)
        #expect(preview.count == 18)
        #expect(preview.hasSuffix("…"))

        let suiteName = "WatchDailyStatsTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let day1 = makeUTCDate(year: 2026, month: 6, day: 10, hour: 14)
        let day2 = makeUTCDate(year: 2026, month: 6, day: 11, hour: 9)
        var stats = WatchDailyStats(dayKey: WatchDailyStats.dayKey(for: day1, calendar: utcCalendar))
        stats.record(text: "测试持久化", at: day1, calendar: utcCalendar)
        stats.save(to: defaults)

        let sameDayLoaded = WatchDailyStats.load(from: defaults, now: day1, calendar: utcCalendar)
        #expect(sameDayLoaded.count == 1)
        #expect(sameDayLoaded.chars == 5)

        let nextDayLoaded = WatchDailyStats.load(from: defaults, now: day2, calendar: utcCalendar)
        #expect(nextDayLoaded.dayKey == "2026-06-11")
        #expect(nextDayLoaded.count == 0)
        #expect(nextDayLoaded.chars == 0)
    }
}

@Suite("WatchLunarCalendar & WorldClock")
struct WatchLunarAndWorldClockTests {
    private let beijingTZ = TimeZone(identifier: "Asia/Shanghai")!

    private func makeBeijingDate(year: Int, month: Int, day: Int) -> Date {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = beijingTZ
        return calendar.date(from: DateComponents(year: year, month: month, day: day, hour: 12))!
    }

    @Test("中文农历格式化准确支持冬月、腊月、正月与闰月")
    func lunarDateFormatting() {
        // 2024-12-22 -> 农历冬月廿二
        let winterSolstice2024 = makeBeijingDate(year: 2024, month: 12, day: 22)
        #expect(WatchLunarCalendar.lunarDateString(for: winterSolstice2024, timeZone: beijingTZ) == "冬月廿二")

        // 2025-01-07 -> 农历腊月初八
        let laba2025 = makeBeijingDate(year: 2025, month: 1, day: 7)
        #expect(WatchLunarCalendar.lunarDateString(for: laba2025, timeZone: beijingTZ) == "腊月初八")

        // 2025-01-29 -> 农历正月初一
        let springFestival2025 = makeBeijingDate(year: 2025, month: 1, day: 29)
        #expect(WatchLunarCalendar.lunarDateString(for: springFestival2025, timeZone: beijingTZ) == "正月初一")

        // 2025-07-25 -> 农历闰六月初一
        let leapSixthMonth2025 = makeBeijingDate(year: 2025, month: 7, day: 25)
        #expect(WatchLunarCalendar.lunarDateString(for: leapSixthMonth2025, timeZone: beijingTZ) == "闰六月初一")
    }

    @Test("本周日历条始终周一至周日 7 格且准确高亮当天")
    func weekCalendarMondayToSunday() {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = beijingTZ

        // 2025-01-08 is Wednesday -> week is Jan 6 (Mon) .. Jan 12 (Sun)
        let wednesday = makeBeijingDate(year: 2025, month: 1, day: 8)
        let items = WatchLunarCalendar.currentWeekDays(for: wednesday, calendar: calendar)
        #expect(items.count == 7)
        #expect(items.map(\.weekdaySymbol) == ["一", "二", "三", "四", "五", "六", "日"])
        #expect(items.map(\.dayNumber) == [6, 7, 8, 9, 10, 11, 12])
        #expect(items.filter(\.isToday).map(\.id) == [2])

        // 2025-01-12 is Sunday -> still maps to index 6 of the same week
        let sunday = makeBeijingDate(year: 2025, month: 1, day: 12)
        let sundayItems = WatchLunarCalendar.currentWeekDays(for: sunday, calendar: calendar)
        #expect(sundayItems.map(\.dayNumber) == [6, 7, 8, 9, 10, 11, 12])
        #expect(sundayItems.filter(\.isToday).map(\.id) == [6])

        let progress = WatchLunarCalendar.monthProgress(for: makeBeijingDate(year: 2025, month: 1, day: 15), calendar: calendar)
        #expect(abs(progress - (15.0 / 31.0)) < 0.0001)
    }

    @Test("世界时钟 5 个城市时间与 24 小时进度计算准确")
    func worldClockCitiesCalculation() {
        var utcCal = Calendar(identifier: .gregorian)
        utcCal.timeZone = TimeZone(secondsFromGMT: 0)!
        // 2025-01-15 12:00 UTC (standard time, no DST)
        let noonUTC = utcCal.date(from: DateComponents(year: 2025, month: 1, day: 15, hour: 12, minute: 0))!

        #expect(WorldClockCity.utc.formattedTime(at: noonUTC) == "12:00")
        #expect(WorldClockCity.ldn.formattedTime(at: noonUTC) == "12:00")
        #expect(WorldClockCity.tyo.formattedTime(at: noonUTC) == "21:00")
        #expect(WorldClockCity.nyc.formattedTime(at: noonUTC) == "07:00")
        #expect(WorldClockCity.sfo.formattedTime(at: noonUTC) == "04:00")

        #expect(abs(WorldClockCity.utc.dayProgress(at: noonUTC) - 0.5) < 0.0001)
        #expect(abs(WorldClockCity.tyo.dayProgress(at: noonUTC) - (21.0 / 24.0)) < 0.0001)
        #expect(WorldClockCity.tyo.hourOffsetString(relativeTo: TimeZone(secondsFromGMT: 0)!, at: noonUTC) == "+9H")
        #expect(WorldClockCity.nyc.hourOffsetString(relativeTo: TimeZone(secondsFromGMT: 0)!, at: noonUTC) == "-5H")
    }
}

@Suite("WatchCountdownTimer")
struct WatchCountdownTimerTests {
    let base = Date(timeIntervalSince1970: 1_750_000_000)

    @Test("倒计时状态机：启动、暂停、恢复、完成单次触发与重置")
    func timerLifecycleAndCompletion() {
        var timer = WatchCountdownTimer()
        #expect(timer.state == .idle)
        #expect(timer.remaining(at: base) == 0)
        #expect(timer.progress(at: base) == 0)

        timer.start(minutes: 5, at: base)
        #expect(timer.state == .running)
        #expect(timer.remaining(at: base) == 300)
        #expect(timer.progress(at: base) == 1.0)
        #expect(timer.formattedRemaining(at: base) == "05:00")

        let afterOneMin = base.addingTimeInterval(60)
        #expect(timer.remaining(at: afterOneMin) == 240)
        #expect(abs(timer.progress(at: afterOneMin) - 0.8) < 0.0001)
        #expect(timer.formattedRemaining(at: afterOneMin) == "04:00")
        #expect(timer.compactRemaining(at: afterOneMin) == "4:00")
        let completedEarly = timer.checkCompletion(at: afterOneMin)
        #expect(!completedEarly)

        // Pause freezes remaining time even as clock moves forward.
        timer.pause(at: afterOneMin)
        #expect(timer.state == .paused)
        let laterWhilePaused = afterOneMin.addingTimeInterval(120)
        #expect(timer.remaining(at: laterWhilePaused) == 240)
        let completedWhilePaused = timer.checkCompletion(at: laterWhilePaused)
        #expect(!completedWhilePaused)

        // Resume continues from 240s remaining.
        timer.resume(at: laterWhilePaused)
        #expect(timer.state == .running)
        let almostDone = laterWhilePaused.addingTimeInterval(200)
        #expect(timer.remaining(at: almostDone) == 40)
        #expect(timer.compactRemaining(at: almostDone) == "40s")

        // Reaching zero fires completion notification exactly once.
        let finishedAt = laterWhilePaused.addingTimeInterval(240)
        let firstCompletion = timer.checkCompletion(at: finishedAt)
        #expect(firstCompletion)
        #expect(timer.state == .finished)
        #expect(timer.remaining(at: finishedAt) == 0)
        let secondCompletion = timer.checkCompletion(at: finishedAt.addingTimeInterval(5))
        #expect(!secondCompletion)

        // Reset returns cleanly to idle.
        timer.reset()
        #expect(timer.state == .idle)
        #expect(timer.totalDuration == 0)
        #expect(timer.progress(at: finishedAt) == 0)
    }

    @Test("倒计时状态持久化到 UserDefaults")
    func timerPersistence() {
        let suiteName = "WatchCountdownTimerTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        var timer = WatchCountdownTimer()
        timer.start(minutes: 15, at: base)
        timer.save(to: defaults)

        let loaded = WatchCountdownTimer.load(from: defaults)
        #expect(loaded == timer)
        #expect(loaded.compactRemaining(at: base) == "15m")
    }
}
