import Foundation
#if canImport(UIKit)
import ObjectiveC.runtime
import UIKit
import os
#endif

/// Metadata for a known mainstream iOS app that can be safely brought back to the
/// foreground via its public URL scheme after arming the background audio bridge.
struct ReturnAppEntry: Equatable {
    let app: KnownReturnApp
    let bundleIDs: [String]
    let urlSchemes: [String]
    let displayName: String
}

/// Curated enumeration of mainstream iOS apps (Apple native, China, and global)
/// mapping verified source Bundle IDs to safe foreground-switching public URL schemes.
///
/// Safety policy:
/// - Only include schemes that bring the app to foreground without destructive side effects.
/// - Never include `tel:`, `mailto:`, `javascript:`, `http:`, `https:`, or `facetime:`.
/// - Never include Safari (no side-effect-free foreground return scheme).
enum KnownReturnApp: String, CaseIterable {
    // MARK: 1. Apple Native Apps (safe foreground-return schemes only)
    case appleMessages
    case appleNotes
    case appleMail
    case appleReminders
    case appleCalendar
    case appleFreeform
    case appleShortcuts
    case applePages
    case appleNumbers
    case appleKeynote
    case appleFiles
    case appleMaps
    case appleBooks
    case appleMusic
    case applePodcasts
    case appleStocks
    case applePhotos
    case appleAppStore
    case appleWallet
    case appleJournal
    case appleVoiceMemos
    case appleHome
    case appleHealth
    case appleFitness
    case appleWeather
    case appleFindMy
    case appleTranslate
    case applePasswords
    case appleContacts
    case appleSettings

    // MARK: 2. China IM / Social / Office / Collaboration / Mail / Cloud / Browser / Jobs
    case wechat
    case wecom
    case qq
    case qqInternational
    case tim
    case feishu
    case lark
    case dingTalk
    case tencentDocs
    case tencentMeeting
    case wpsOffice
    case kdocs
    case yuque
    case yinxiang
    case youdaoNote
    case mubu
    case flomo
    case dida
    case tickTick
    case qqMail
    case neteaseMailMaster
    case aliMail
    case baiduNetdisk
    case aliCloudDrive
    case quark
    case ucBrowser
    case baiduApp
    case qqBrowser
    case alookBrowser
    case maimai
    case bossZhipin
    case liepin
    case zhaopin
    case camScanner
    case xmind

    // MARK: 3. China AI Assistants / LLMs
    case doubao
    case deepSeek
    case kimi
    case yuanbao
    case tongyi
    case wenxiaoyan
    case zhipuQingyan
    case metaso
    case coze
    case iflySpark
    case hailuoAI

    // MARK: 4. China Community / Content / Media / Reading / E-Commerce / Life / Travel / Finance
    case xiaohongshu
    case weibo
    case weiboInternational
    case zhihu
    case douban
    case bilibili
    case douyin
    case douyinLite
    case kuaishou
    case toutiao
    case jike
    case baiduTieba
    case hupu
    case nga
    case sspai
    case gcores
    case coolapk
    case smzdm
    case juejin
    case csdn
    case xiaoyuzhou
    case neteaseCloudMusic
    case qqMusic
    case sodaMusic
    case ximalaya
    case weread
    case dedao
    case iqiyi
    case tencentVideo
    case youku
    case mangoTV
    case jianying
    case xingtu
    case taobao
    case tmall
    case jd
    case pinduoduo
    case xianyu
    case dewu
    case vipshop
    case hema
    case dingdong
    case samsClub
    case meituan
    case meituanWaimai
    case eleme
    case dianping
    case amap
    case baiduMap
    case tencentMap
    case didi
    case ctrip
    case fliggy
    case qunar
    case railway12306
    case umetrip
    case alipay
    case unionPay
    case cmbBank
    case cmbLife
    case xueqiu
    case tonghuashun
    case eastmoney
    case keep
    case beike
    case dongchedi
    case autohome
    case sfExpress
    case cainiao

    // MARK: 5. Global IM / Social / Email / Meetings / Office / Notes / Tasks / Dev / AI / Browsers / Utilities
    case whatsapp
    case telegram
    case nicegram
    case discord
    case slack
    case signal
    case line
    case kakaoTalk
    case viber
    case skype
    case messenger
    case facebook
    case instagram
    case threads
    case xTwitter
    case bluesky
    case mastodon
    case ivory
    case reddit
    case snapchat
    case tiktok
    case linkedIn
    case pinterest
    case youtube
    case twitch
    case spotify
    case gmail
    case outlook
    case spark
    case protonMail
    case superhuman
    case fastmail
    case canaryMail
    case microsoftTeams
    case zoom
    case googleMeet
    case googleChat
    case googleDocs
    case googleSheets
    case googleSlides
    case googleDrive
    case googleKeep
    case googleMaps
    case googleTranslate
    case googleCalendar
    case microsoftWord
    case microsoftExcel
    case microsoftPowerPoint
    case microsoftOneNote
    case microsoftToDo
    case notion
    case obsidian
    case craft
    case bear
    case evernote
    case logseq
    case capacities
    case heptabase
    case things3
    case todoist
    case omniFocus
    case fantastical
    case drafts
    case dayOne
    case ulysses
    case iaWriter
    case goodNotes
    case notability
    case linear
    case jira
    case confluence
    case trello
    case asana
    case figma
    case github
    case workingCopy
    case termius
    case blinkShell
    case prompt
    case runestone
    case chatgpt
    case claude
    case perplexity
    case gemini
    case grok
    case poe
    case microsoftCopilot
    case chrome
    case arcSearch
    case firefox
    case edge
    case brave
    case amazon
    case uber
    case airbnb
    case duolingo
    case anki
    case readwiseReader
    case reeder
    case onePassword
    case bitwarden
    case raycast

    var entry: ReturnAppEntry {
        switch self {
        // MARK: 1. Apple Native Apps
        case .appleMessages:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.MobileSMS"], urlSchemes: ["sms://"], displayName: "信息")
        case .appleNotes:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.mobilenotes"], urlSchemes: ["mobilenotes://"], displayName: "备忘录")
        case .appleMail:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.mobilemail"], urlSchemes: ["message://"], displayName: "邮件")
        case .appleReminders:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.reminders"], urlSchemes: ["x-apple-reminderkit://"], displayName: "提醒事项")
        case .appleCalendar:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.mobilecal"], urlSchemes: ["calshow://"], displayName: "日历")
        case .appleFreeform:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.freeform"], urlSchemes: ["freeform://"], displayName: "无边记")
        case .appleShortcuts:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.shortcuts"], urlSchemes: ["shortcuts://"], displayName: "快捷指令")
        case .applePages:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Pages"], urlSchemes: ["pages://"], displayName: "Pages")
        case .appleNumbers:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Numbers"], urlSchemes: ["numbers://"], displayName: "Numbers")
        case .appleKeynote:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Keynote"], urlSchemes: ["keynote://"], displayName: "Keynote")
        case .appleFiles:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.DocumentsApp"], urlSchemes: ["shareddocuments://"], displayName: "文件")
        case .appleMaps:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Maps"], urlSchemes: ["maps://"], displayName: "地图")
        case .appleBooks:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.iBooks"], urlSchemes: ["ibooks://"], displayName: "图书")
        case .appleMusic:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Music"], urlSchemes: ["music://"], displayName: "音乐")
        case .applePodcasts:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.podcasts"], urlSchemes: ["podcasts://"], displayName: "播客")
        case .appleStocks:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.stocks"], urlSchemes: ["stocks://"], displayName: "股市")
        case .applePhotos:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.mobileslideshow"], urlSchemes: ["photos-redirect://"], displayName: "照片")
        case .appleAppStore:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.AppStore"], urlSchemes: ["itms-apps://"], displayName: "App Store")
        case .appleWallet:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Passbook"], urlSchemes: ["shoebox://"], displayName: "钱包")
        case .appleJournal:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.journal"], urlSchemes: ["moments://"], displayName: "日记")
        case .appleVoiceMemos:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.VoiceMemos"], urlSchemes: ["voicememos://"], displayName: "语音备忘录")
        case .appleHome:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Home"], urlSchemes: ["com.apple.home://"], displayName: "家庭")
        case .appleHealth:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Health"], urlSchemes: ["x-apple-health://"], displayName: "健康")
        case .appleFitness:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Fitness"], urlSchemes: ["fitnessapp://"], displayName: "健身")
        case .appleWeather:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.weather"], urlSchemes: ["weather://"], displayName: "天气")
        case .appleFindMy:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.findmy"], urlSchemes: ["findmy://"], displayName: "查找")
        case .appleTranslate:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Translate"], urlSchemes: ["translate://"], displayName: "翻译")
        case .applePasswords:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Passwords"], urlSchemes: ["passwords://"], displayName: "密码")
        case .appleContacts:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.MobileAddressBook"], urlSchemes: ["contacts://"], displayName: "通讯录")
        case .appleSettings:
            return ReturnAppEntry(app: self, bundleIDs: ["com.apple.Preferences"], urlSchemes: ["App-prefs:"], displayName: "设置")

        // MARK: 2. China IM / Social / Office / Collaboration / Mail / Cloud / Browser / Jobs
        case .wechat:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.xin"], urlSchemes: ["weixin://", "wechat://"], displayName: "微信")
        case .wecom:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.ww"], urlSchemes: ["wxwork://"], displayName: "企业微信")
        case .qq:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.mqq"], urlSchemes: ["mqq://"], displayName: "QQ")
        case .qqInternational:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.mqqinternational"], urlSchemes: ["mqqiapi://"], displayName: "QQ 国际版")
        case .tim:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.tim"], urlSchemes: ["tim://"], displayName: "TIM")
        case .feishu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.bytedance.ee.lark", "com.ss.iphone.lark"], urlSchemes: ["feishu://", "lark://"], displayName: "飞书")
        case .lark:
            return ReturnAppEntry(app: self, bundleIDs: ["com.bytedance.ee.lark.oversea"], urlSchemes: ["lark://", "feishu://"], displayName: "Lark")
        case .dingTalk:
            return ReturnAppEntry(app: self, bundleIDs: ["com.laiwang.DingTalk"], urlSchemes: ["dingtalk://"], displayName: "钉钉")
        case .tencentDocs:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.docs"], urlSchemes: ["tencentdocs://"], displayName: "腾讯文档")
        case .tencentMeeting:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.meeting"], urlSchemes: ["wemeet://"], displayName: "腾讯会议")
        case .wpsOffice:
            return ReturnAppEntry(app: self, bundleIDs: ["com.kingsoft.www.office.wpsoffice", "com.kingsoft.www.office.wpsoffice.pro"], urlSchemes: ["kingsoftofficeapp://"], displayName: "WPS Office")
        case .kdocs:
            return ReturnAppEntry(app: self, bundleIDs: ["com.kingsoft.kdocs"], urlSchemes: ["kdocs://"], displayName: "金山文档")
        case .yuque:
            return ReturnAppEntry(app: self, bundleIDs: ["com.yuque.ios"], urlSchemes: ["yuque://"], displayName: "语雀")
        case .yinxiang:
            return ReturnAppEntry(app: self, bundleIDs: ["com.yinxiang.iPhone"], urlSchemes: ["yinxiang://"], displayName: "印象笔记")
        case .youdaoNote:
            return ReturnAppEntry(app: self, bundleIDs: ["com.youdao.note.iphone"], urlSchemes: ["youdaonote://"], displayName: "有道云笔记")
        case .mubu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.mubu.app"], urlSchemes: ["mubu://"], displayName: "幕布")
        case .flomo:
            return ReturnAppEntry(app: self, bundleIDs: ["com.flomoapp.flomo"], urlSchemes: ["flomo://"], displayName: "Flomo")
        case .dida:
            return ReturnAppEntry(app: self, bundleIDs: ["com.appest.dida"], urlSchemes: ["dida://", "ticktick://"], displayName: "滴答清单")
        case .tickTick:
            return ReturnAppEntry(app: self, bundleIDs: ["com.appest.TickTick"], urlSchemes: ["ticktick://", "dida://"], displayName: "TickTick")
        case .qqMail:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.qqmail"], urlSchemes: ["qqmail://"], displayName: "QQ 邮箱")
        case .neteaseMailMaster:
            return ReturnAppEntry(app: self, bundleIDs: ["com.netease.mailmaster"], urlSchemes: ["mailmaster://"], displayName: "网易邮箱大师")
        case .aliMail:
            return ReturnAppEntry(app: self, bundleIDs: ["com.alibaba.alidmail"], urlSchemes: ["alimail://"], displayName: "阿里邮箱")
        case .baiduNetdisk:
            return ReturnAppEntry(app: self, bundleIDs: ["com.baidu.netdisk"], urlSchemes: ["baiduyun://"], displayName: "百度网盘")
        case .aliCloudDrive:
            return ReturnAppEntry(app: self, bundleIDs: ["com.alicloud.smartdrive"], urlSchemes: ["smartdrive://"], displayName: "阿里云盘")
        case .quark:
            return ReturnAppEntry(app: self, bundleIDs: ["com.quark.browser", "com.ucweb.iphone.quark"], urlSchemes: ["quark://"], displayName: "夸克")
        case .ucBrowser:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ucweb.iphone.lowversion"], urlSchemes: ["ucbrowser://", "quark://"], displayName: "UC 浏览器")
        case .baiduApp:
            return ReturnAppEntry(app: self, bundleIDs: ["com.baidu.BaiduMobile"], urlSchemes: ["baiduboxapp://"], displayName: "百度")
        case .qqBrowser:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.mttlite"], urlSchemes: ["mttbrowser://"], displayName: "QQ 浏览器")
        case .alookBrowser:
            return ReturnAppEntry(app: self, bundleIDs: ["com.alook.browser"], urlSchemes: ["alook://"], displayName: "Alook 浏览器")
        case .maimai:
            return ReturnAppEntry(app: self, bundleIDs: ["com.taou.maimai"], urlSchemes: ["maimai://"], displayName: "脉脉")
        case .bossZhipin:
            return ReturnAppEntry(app: self, bundleIDs: ["com.hpbr.bosszhipin"], urlSchemes: ["bosszhipin://"], displayName: "BOSS 直聘")
        case .liepin:
            return ReturnAppEntry(app: self, bundleIDs: ["com.lietou.mishu"], urlSchemes: ["liepin://"], displayName: "猎聘")
        case .zhaopin:
            return ReturnAppEntry(app: self, bundleIDs: ["com.zhaopin.social"], urlSchemes: ["zhaopin://"], displayName: "智联招聘")
        case .camScanner:
            return ReturnAppEntry(app: self, bundleIDs: ["com.intsig.CamScanner"], urlSchemes: ["camscanner://"], displayName: "扫描全能王")
        case .xmind:
            return ReturnAppEntry(app: self, bundleIDs: ["net.xmind.ios"], urlSchemes: ["xmind://"], displayName: "XMind")

        // MARK: 3. China AI Assistants / LLMs
        case .doubao:
            return ReturnAppEntry(app: self, bundleIDs: ["com.bot.doubao", "com.bytedance.doubao"], urlSchemes: ["doubao://"], displayName: "豆包")
        case .deepSeek:
            return ReturnAppEntry(app: self, bundleIDs: ["com.deepseek.chat"], urlSchemes: ["deepseek://"], displayName: "DeepSeek")
        case .kimi:
            return ReturnAppEntry(app: self, bundleIDs: ["com.moonshot.kimi"], urlSchemes: ["kimi://"], displayName: "Kimi")
        case .yuanbao:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.hunyuan.app.chat"], urlSchemes: ["hunyuan://"], displayName: "腾讯元宝")
        case .tongyi:
            return ReturnAppEntry(app: self, bundleIDs: ["com.alibaba.tongyi"], urlSchemes: ["tongyi://"], displayName: "通义")
        case .wenxiaoyan:
            return ReturnAppEntry(app: self, bundleIDs: ["com.baidu.yiyan"], urlSchemes: ["yiyan://"], displayName: "文小言")
        case .zhipuQingyan:
            return ReturnAppEntry(app: self, bundleIDs: ["com.zhipuai.qingyan"], urlSchemes: ["zhipuqingyan://"], displayName: "智谱清言")
        case .metaso:
            return ReturnAppEntry(app: self, bundleIDs: ["com.metaso.app"], urlSchemes: ["metaso://"], displayName: "秘塔 AI 搜索")
        case .coze:
            return ReturnAppEntry(app: self, bundleIDs: ["com.bytedance.coze"], urlSchemes: ["coze://"], displayName: "扣子")
        case .iflySpark:
            return ReturnAppEntry(app: self, bundleIDs: ["com.iflytek.spark"], urlSchemes: ["iflyspark://"], displayName: "讯飞星火")
        case .hailuoAI:
            return ReturnAppEntry(app: self, bundleIDs: ["com.minimax.hailuo"], urlSchemes: ["hailuoai://"], displayName: "海螺 AI")

        // MARK: 4. China Community / Content / Media / Reading / E-Commerce / Life / Travel / Finance
        case .xiaohongshu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.xingin.discover"], urlSchemes: ["xhsdiscover://"], displayName: "小红书")
        case .weibo:
            return ReturnAppEntry(app: self, bundleIDs: ["com.sina.weibo"], urlSchemes: ["sinaweibo://"], displayName: "微博")
        case .weiboInternational:
            return ReturnAppEntry(app: self, bundleIDs: ["com.weibo.international"], urlSchemes: ["weibointernational://"], displayName: "微博国际版")
        case .zhihu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.zhihu.ios"], urlSchemes: ["zhihu://"], displayName: "知乎")
        case .douban:
            return ReturnAppEntry(app: self, bundleIDs: ["com.douban.frodo"], urlSchemes: ["douban://"], displayName: "豆瓣")
        case .bilibili:
            return ReturnAppEntry(app: self, bundleIDs: ["tv.danmaku.bilianime"], urlSchemes: ["bilibili://"], displayName: "哔哩哔哩")
        case .douyin:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ss.iphone.ugc.Aweme"], urlSchemes: ["snssdk1128://"], displayName: "抖音")
        case .douyinLite:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ss.iphone.ugc.aweme.lite"], urlSchemes: ["snssdk2329://"], displayName: "抖音极速版")
        case .kuaishou:
            return ReturnAppEntry(app: self, bundleIDs: ["com.jiangjia.gif"], urlSchemes: ["kwai://"], displayName: "快手")
        case .toutiao:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ss.iphone.article.News"], urlSchemes: ["snssdk141://"], displayName: "今日头条")
        case .jike:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ruguoapp.jike"], urlSchemes: ["jike://"], displayName: "即刻")
        case .baiduTieba:
            return ReturnAppEntry(app: self, bundleIDs: ["com.baidu.tieba"], urlSchemes: ["com.baidu.tieba://"], displayName: "百度贴吧")
        case .hupu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.hupu.games"], urlSchemes: ["hupu://"], displayName: "虎扑")
        case .nga:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ngabbs.ngaclient"], urlSchemes: ["nga://"], displayName: "NGA")
        case .sspai:
            return ReturnAppEntry(app: self, bundleIDs: ["com.sspai.client"], urlSchemes: ["sspai://"], displayName: "少数派")
        case .gcores:
            return ReturnAppEntry(app: self, bundleIDs: ["com.gcores.app"], urlSchemes: ["gcores://"], displayName: "机核")
        case .coolapk:
            return ReturnAppEntry(app: self, bundleIDs: ["com.coolapk.market"], urlSchemes: ["coolmarket://"], displayName: "酷安")
        case .smzdm:
            return ReturnAppEntry(app: self, bundleIDs: ["com.smzdm.client.ios"], urlSchemes: ["smzdm://"], displayName: "什么值得买")
        case .juejin:
            return ReturnAppEntry(app: self, bundleIDs: ["im.juejin.client"], urlSchemes: ["juejin://"], displayName: "掘金")
        case .csdn:
            return ReturnAppEntry(app: self, bundleIDs: ["net.csdn.CsdnPlus"], urlSchemes: ["csdnapp://"], displayName: "CSDN")
        case .xiaoyuzhou:
            return ReturnAppEntry(app: self, bundleIDs: ["app.podcast.cosmos"], urlSchemes: ["xiaoyuzhou://"], displayName: "小宇宙")
        case .neteaseCloudMusic:
            return ReturnAppEntry(app: self, bundleIDs: ["com.netease.cloudmusic"], urlSchemes: ["orpheus://"], displayName: "网易云音乐")
        case .qqMusic:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.QQMusic"], urlSchemes: ["qqmusic://"], displayName: "QQ 音乐")
        case .sodaMusic:
            return ReturnAppEntry(app: self, bundleIDs: ["com.luna.music"], urlSchemes: ["luna://"], displayName: "汽水音乐")
        case .ximalaya:
            return ReturnAppEntry(app: self, bundleIDs: ["com.gemd.iting"], urlSchemes: ["iting://"], displayName: "喜马拉雅")
        case .weread:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.weread"], urlSchemes: ["weread://"], displayName: "微信读书")
        case .dedao:
            return ReturnAppEntry(app: self, bundleIDs: ["com.luojilab.LuoJiFM-IOS"], urlSchemes: ["dedao://"], displayName: "得到")
        case .iqiyi:
            return ReturnAppEntry(app: self, bundleIDs: ["com.qiyi.iphone"], urlSchemes: ["qiyi-iphone://"], displayName: "爱奇艺")
        case .tencentVideo:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.live4iphone"], urlSchemes: ["tenvideo://"], displayName: "腾讯视频")
        case .youku:
            return ReturnAppEntry(app: self, bundleIDs: ["com.youku.YouKu"], urlSchemes: ["youku://"], displayName: "优酷")
        case .mangoTV:
            return ReturnAppEntry(app: self, bundleIDs: ["com.hunantv.imgotv"], urlSchemes: ["imgotv://"], displayName: "芒果 TV")
        case .jianying:
            return ReturnAppEntry(app: self, bundleIDs: ["com.lemon.lv"], urlSchemes: ["jianying://"], displayName: "剪映")
        case .xingtu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.xt.retouch"], urlSchemes: ["xingtu://"], displayName: "醒图")
        case .taobao:
            return ReturnAppEntry(app: self, bundleIDs: ["com.taobao.taobao4iphone"], urlSchemes: ["taobao://"], displayName: "淘宝")
        case .tmall:
            return ReturnAppEntry(app: self, bundleIDs: ["com.taobao.tmall"], urlSchemes: ["tmall://"], displayName: "天猫")
        case .jd:
            return ReturnAppEntry(app: self, bundleIDs: ["com.360buy.jdmobile"], urlSchemes: ["openapp.jdmobile://"], displayName: "京东")
        case .pinduoduo:
            return ReturnAppEntry(app: self, bundleIDs: ["com.xunmeng.pinduoduo"], urlSchemes: ["pinduoduo://"], displayName: "拼多多")
        case .xianyu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.taobao.fleamarket"], urlSchemes: ["fleamarket://"], displayName: "闲鱼")
        case .dewu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.siwuai.duapp"], urlSchemes: ["duapp://"], displayName: "得物")
        case .vipshop:
            return ReturnAppEntry(app: self, bundleIDs: ["com.vipshop.iphone"], urlSchemes: ["vipshop://"], displayName: "唯品会")
        case .hema:
            return ReturnAppEntry(app: self, bundleIDs: ["com.wdk.hmxs"], urlSchemes: ["wdkhema://"], displayName: "盒马")
        case .dingdong:
            return ReturnAppEntry(app: self, bundleIDs: ["com.yaya.zone"], urlSchemes: ["ddmc://"], displayName: "叮咚买菜")
        case .samsClub:
            return ReturnAppEntry(app: self, bundleIDs: ["com.samsclub.cn"], urlSchemes: ["samsclub://"], displayName: "山姆")
        case .meituan:
            return ReturnAppEntry(app: self, bundleIDs: ["com.meituan.imeituan"], urlSchemes: ["imeituan://"], displayName: "美团")
        case .meituanWaimai:
            return ReturnAppEntry(app: self, bundleIDs: ["com.meituan.itakeaway"], urlSchemes: ["meituanwaimai://"], displayName: "美团外卖")
        case .eleme:
            return ReturnAppEntry(app: self, bundleIDs: ["me.ele.ios.eleme"], urlSchemes: ["eleme://"], displayName: "饿了么")
        case .dianping:
            return ReturnAppEntry(app: self, bundleIDs: ["com.dianping.dpscope"], urlSchemes: ["dianping://"], displayName: "大众点评")
        case .amap:
            return ReturnAppEntry(app: self, bundleIDs: ["com.autonavi.amap"], urlSchemes: ["iosamap://"], displayName: "高德地图")
        case .baiduMap:
            return ReturnAppEntry(app: self, bundleIDs: ["com.baidu.map"], urlSchemes: ["baidumap://"], displayName: "百度地图")
        case .tencentMap:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tencent.sosomap"], urlSchemes: ["qqmap://"], displayName: "腾讯地图")
        case .didi:
            return ReturnAppEntry(app: self, bundleIDs: ["com.xiaojukeji.didi"], urlSchemes: ["diditaxi://"], displayName: "滴滴出行")
        case .ctrip:
            return ReturnAppEntry(app: self, bundleIDs: ["ctrip.wireless"], urlSchemes: ["ctrip://"], displayName: "携程")
        case .fliggy:
            return ReturnAppEntry(app: self, bundleIDs: ["com.taobao.travel"], urlSchemes: ["taobaotravel://"], displayName: "飞猪")
        case .qunar:
            return ReturnAppEntry(app: self, bundleIDs: ["com.qunar.iphoneclient8"], urlSchemes: ["qunariphone://"], displayName: "去哪儿")
        case .railway12306:
            return ReturnAppEntry(app: self, bundleIDs: ["cn.12306.rails12306"], urlSchemes: ["cn.12306://"], displayName: "铁路 12306")
        case .umetrip:
            return ReturnAppEntry(app: self, bundleIDs: ["com.umetrip.umetrip"], urlSchemes: ["umetrip://"], displayName: "航旅纵横")
        case .alipay:
            return ReturnAppEntry(app: self, bundleIDs: ["com.alipay.iphoneclient"], urlSchemes: ["alipay://"], displayName: "支付宝")
        case .unionPay:
            return ReturnAppEntry(app: self, bundleIDs: ["com.unionpay.chsp"], urlSchemes: ["upwallet://"], displayName: "云闪付")
        case .cmbBank:
            return ReturnAppEntry(app: self, bundleIDs: ["com.cmbchina.MPB"], urlSchemes: ["cmbmobilebank://"], displayName: "招商银行")
        case .cmbLife:
            return ReturnAppEntry(app: self, bundleIDs: ["com.cmbchina.ccd.pluto.cmbActivity"], urlSchemes: ["cmblife://"], displayName: "掌上生活")
        case .xueqiu:
            return ReturnAppEntry(app: self, bundleIDs: ["com.xueqiu.iphone"], urlSchemes: ["xueqiu://"], displayName: "雪球")
        case .tonghuashun:
            return ReturnAppEntry(app: self, bundleIDs: ["com.hexin.plat.ios"], urlSchemes: ["amihexin://"], displayName: "同花顺")
        case .eastmoney:
            return ReturnAppEntry(app: self, bundleIDs: ["com.eastmoney.iphone"], urlSchemes: ["eastmoney://"], displayName: "东方财富")
        case .keep:
            return ReturnAppEntry(app: self, bundleIDs: ["com.gotokeep.keep"], urlSchemes: ["keep://"], displayName: "Keep")
        case .beike:
            return ReturnAppEntry(app: self, bundleIDs: ["com.lianjia.beike"], urlSchemes: ["lianjiabeike://"], displayName: "贝壳找房")
        case .dongchedi:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ss.iphone.auto"], urlSchemes: ["snssdk36://"], displayName: "懂车帝")
        case .autohome:
            return ReturnAppEntry(app: self, bundleIDs: ["com.autohome"], urlSchemes: ["autohome://"], displayName: "汽车之家")
        case .sfExpress:
            return ReturnAppEntry(app: self, bundleIDs: ["com.sf-express.sf-express"], urlSchemes: ["sfexpress://"], displayName: "顺丰速运")
        case .cainiao:
            return ReturnAppEntry(app: self, bundleIDs: ["com.cainiao.cnwireless"], urlSchemes: ["cainiao://"], displayName: "菜鸟")

        // MARK: 5. Global IM / Social / Email / Meetings / Office / Notes / Tasks / Dev / AI / Browsers / Utilities
        case .whatsapp:
            return ReturnAppEntry(app: self, bundleIDs: ["net.whatsapp.WhatsApp", "net.whatsapp.WhatsAppSMB"], urlSchemes: ["whatsapp://"], displayName: "WhatsApp")
        case .telegram:
            return ReturnAppEntry(app: self, bundleIDs: ["ph.telegra.Telegraph"], urlSchemes: ["tg://"], displayName: "Telegram")
        case .nicegram:
            return ReturnAppEntry(app: self, bundleIDs: ["app.nicegram"], urlSchemes: ["nicegram://"], displayName: "Nicegram")
        case .discord:
            return ReturnAppEntry(app: self, bundleIDs: ["com.hammerandchisel.discord"], urlSchemes: ["discord://"], displayName: "Discord")
        case .slack:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tinyspeck.chatlyio"], urlSchemes: ["slack://"], displayName: "Slack")
        case .signal:
            return ReturnAppEntry(app: self, bundleIDs: ["org.whispersystems.signal"], urlSchemes: ["sgnl://"], displayName: "Signal")
        case .line:
            return ReturnAppEntry(app: self, bundleIDs: ["jp.naver.line"], urlSchemes: ["line://"], displayName: "Line")
        case .kakaoTalk:
            return ReturnAppEntry(app: self, bundleIDs: ["com.iwilab.KakaoTalk"], urlSchemes: ["kakaotalk://"], displayName: "KakaoTalk")
        case .viber:
            return ReturnAppEntry(app: self, bundleIDs: ["com.viber"], urlSchemes: ["viber://"], displayName: "Viber")
        case .skype:
            return ReturnAppEntry(app: self, bundleIDs: ["com.skype.skype"], urlSchemes: ["skype://"], displayName: "Skype")
        case .messenger:
            return ReturnAppEntry(app: self, bundleIDs: ["com.facebook.Messenger"], urlSchemes: ["fb-messenger://"], displayName: "Messenger")
        case .facebook:
            return ReturnAppEntry(app: self, bundleIDs: ["com.facebook.Facebook"], urlSchemes: ["fb://"], displayName: "Facebook")
        case .instagram:
            return ReturnAppEntry(app: self, bundleIDs: ["com.burbn.instagram"], urlSchemes: ["instagram://"], displayName: "Instagram")
        case .threads:
            return ReturnAppEntry(app: self, bundleIDs: ["com.burbn.barcelona"], urlSchemes: ["barcelona://"], displayName: "Threads")
        case .xTwitter:
            return ReturnAppEntry(app: self, bundleIDs: ["com.atebits.Tweetie2"], urlSchemes: ["twitter://", "x://"], displayName: "X / Twitter")
        case .bluesky:
            return ReturnAppEntry(app: self, bundleIDs: ["xyz.blueskyweb.app"], urlSchemes: ["bluesky://"], displayName: "Bluesky")
        case .mastodon:
            return ReturnAppEntry(app: self, bundleIDs: ["org.joinmastodon.app"], urlSchemes: ["mastodon://"], displayName: "Mastodon")
        case .ivory:
            return ReturnAppEntry(app: self, bundleIDs: ["com.tapbots.Ivory"], urlSchemes: ["ivory://"], displayName: "Ivory")
        case .reddit:
            return ReturnAppEntry(app: self, bundleIDs: ["com.reddit.Reddit"], urlSchemes: ["reddit://"], displayName: "Reddit")
        case .snapchat:
            return ReturnAppEntry(app: self, bundleIDs: ["com.toyopagroup.picaboo"], urlSchemes: ["snapchat://"], displayName: "Snapchat")
        case .tiktok:
            return ReturnAppEntry(app: self, bundleIDs: ["com.zhiliaoapp.musically"], urlSchemes: ["snssdk1233://", "tiktok://"], displayName: "TikTok")
        case .linkedIn:
            return ReturnAppEntry(app: self, bundleIDs: ["com.linkedin.LinkedIn"], urlSchemes: ["linkedin://"], displayName: "LinkedIn")
        case .pinterest:
            return ReturnAppEntry(app: self, bundleIDs: ["pinterest"], urlSchemes: ["pinterest://"], displayName: "Pinterest")
        case .youtube:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.ios.youtube"], urlSchemes: ["youtube://"], displayName: "YouTube")
        case .twitch:
            return ReturnAppEntry(app: self, bundleIDs: ["tv.twitch"], urlSchemes: ["twitch://"], displayName: "Twitch")
        case .spotify:
            return ReturnAppEntry(app: self, bundleIDs: ["com.spotify.client"], urlSchemes: ["spotify://"], displayName: "Spotify")
        case .gmail:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Gmail"], urlSchemes: ["googlegmail://"], displayName: "Gmail")
        case .outlook:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.Office.Outlook"], urlSchemes: ["ms-outlook://"], displayName: "Outlook")
        case .spark:
            return ReturnAppEntry(app: self, bundleIDs: ["com.readdle.smartemail", "com.readdle.SparkDesktop"], urlSchemes: ["readdle-spark://"], displayName: "Spark")
        case .protonMail:
            return ReturnAppEntry(app: self, bundleIDs: ["ch.protonmail.protonmail"], urlSchemes: ["protonmail://"], displayName: "Proton Mail")
        case .superhuman:
            return ReturnAppEntry(app: self, bundleIDs: ["com.superhuman.Superhuman"], urlSchemes: ["superhuman://"], displayName: "Superhuman")
        case .fastmail:
            return ReturnAppEntry(app: self, bundleIDs: ["com.fastmail.Fastmail"], urlSchemes: ["fastmail://"], displayName: "Fastmail")
        case .canaryMail:
            return ReturnAppEntry(app: self, bundleIDs: ["io.canarymail.canarymail"], urlSchemes: ["canarymail://"], displayName: "Canary Mail")
        case .microsoftTeams:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.skype.teams"], urlSchemes: ["msteams://"], displayName: "Microsoft Teams")
        case .zoom:
            return ReturnAppEntry(app: self, bundleIDs: ["us.zoom.videomeetings"], urlSchemes: ["zoomus://"], displayName: "Zoom")
        case .googleMeet:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.meetings"], urlSchemes: ["gmeet://"], displayName: "Google Meet")
        case .googleChat:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Dynamite"], urlSchemes: ["gchat://"], displayName: "Google Chat")
        case .googleDocs:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Docs"], urlSchemes: ["googledocs://"], displayName: "Google Docs")
        case .googleSheets:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Sheets"], urlSchemes: ["googlesheets://"], displayName: "Google Sheets")
        case .googleSlides:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Slides"], urlSchemes: ["googleslides://"], displayName: "Google Slides")
        case .googleDrive:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Drive"], urlSchemes: ["googledrive://"], displayName: "Google Drive")
        case .googleKeep:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Keep"], urlSchemes: ["comgooglekeep://"], displayName: "Google Keep")
        case .googleMaps:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Maps"], urlSchemes: ["comgooglemaps://"], displayName: "Google Maps")
        case .googleTranslate:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Translate"], urlSchemes: ["googletranslate://"], displayName: "Google Translate")
        case .googleCalendar:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.calendar"], urlSchemes: ["googlecalendar://"], displayName: "Google Calendar")
        case .microsoftWord:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.Office.Word"], urlSchemes: ["ms-word://"], displayName: "Microsoft Word")
        case .microsoftExcel:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.Office.Excel"], urlSchemes: ["ms-excel://"], displayName: "Microsoft Excel")
        case .microsoftPowerPoint:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.Office.Powerpoint"], urlSchemes: ["ms-powerpoint://"], displayName: "Microsoft PowerPoint")
        case .microsoftOneNote:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.onenote"], urlSchemes: ["onenote://"], displayName: "Microsoft OneNote")
        case .microsoftToDo:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.to-do"], urlSchemes: ["ms-to-do://"], displayName: "Microsoft To Do")
        case .notion:
            return ReturnAppEntry(app: self, bundleIDs: ["notion.id"], urlSchemes: ["notion://"], displayName: "Notion")
        case .obsidian:
            return ReturnAppEntry(app: self, bundleIDs: ["md.obsidian"], urlSchemes: ["obsidian://"], displayName: "Obsidian")
        case .craft:
            return ReturnAppEntry(app: self, bundleIDs: ["com.lukilabs.lukiapp"], urlSchemes: ["craftdocs://"], displayName: "Craft")
        case .bear:
            return ReturnAppEntry(app: self, bundleIDs: ["net.shinyfrog.bear-iOS"], urlSchemes: ["bear://"], displayName: "Bear")
        case .evernote:
            return ReturnAppEntry(app: self, bundleIDs: ["com.evernote.iPhone.Evernote"], urlSchemes: ["evernote://"], displayName: "Evernote")
        case .logseq:
            return ReturnAppEntry(app: self, bundleIDs: ["com.logseq.logseq"], urlSchemes: ["logseq://"], displayName: "Logseq")
        case .capacities:
            return ReturnAppEntry(app: self, bundleIDs: ["io.capacities.app"], urlSchemes: ["capacities://"], displayName: "Capacities")
        case .heptabase:
            return ReturnAppEntry(app: self, bundleIDs: ["app.heptabase.ios"], urlSchemes: ["heptabase://"], displayName: "Heptabase")
        case .things3:
            return ReturnAppEntry(app: self, bundleIDs: ["com.culturedcode.ThingsiPhone"], urlSchemes: ["things://"], displayName: "Things 3")
        case .todoist:
            return ReturnAppEntry(app: self, bundleIDs: ["com.todoist.ios"], urlSchemes: ["todoist://"], displayName: "Todoist")
        case .omniFocus:
            return ReturnAppEntry(app: self, bundleIDs: ["com.omnigroup.OmniFocus3", "com.omnigroup.OmniFocus4"], urlSchemes: ["omnifocus://"], displayName: "OmniFocus")
        case .fantastical:
            return ReturnAppEntry(app: self, bundleIDs: ["com.flexibits.fantastical2.iphone"], urlSchemes: ["fantastical2://"], displayName: "Fantastical")
        case .drafts:
            return ReturnAppEntry(app: self, bundleIDs: ["com.agiletortoise.Drafts5"], urlSchemes: ["drafts://"], displayName: "Drafts")
        case .dayOne:
            return ReturnAppEntry(app: self, bundleIDs: ["com.bloombuilt.dayone-ios"], urlSchemes: ["dayone://"], displayName: "Day One")
        case .ulysses:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ulyssesapp.ios"], urlSchemes: ["ulysses://"], displayName: "Ulysses")
        case .iaWriter:
            return ReturnAppEntry(app: self, bundleIDs: ["pro.writer.ios"], urlSchemes: ["ia-writer://"], displayName: "iA Writer")
        case .goodNotes:
            return ReturnAppEntry(app: self, bundleIDs: ["com.goodnotesapp.x"], urlSchemes: ["goodnotes6://", "goodnotes5://"], displayName: "GoodNotes")
        case .notability:
            return ReturnAppEntry(app: self, bundleIDs: ["com.gingerlabs.Notability"], urlSchemes: ["notability://"], displayName: "Notability")
        case .linear:
            return ReturnAppEntry(app: self, bundleIDs: ["com.linear.ios"], urlSchemes: ["linear://"], displayName: "Linear")
        case .jira:
            return ReturnAppEntry(app: self, bundleIDs: ["com.atlassian.jira.mobile"], urlSchemes: ["jira://"], displayName: "Jira")
        case .confluence:
            return ReturnAppEntry(app: self, bundleIDs: ["com.atlassian.confluence.mobile"], urlSchemes: ["confluence://"], displayName: "Confluence")
        case .trello:
            return ReturnAppEntry(app: self, bundleIDs: ["com.fogcreek.trello"], urlSchemes: ["trello://"], displayName: "Trello")
        case .asana:
            return ReturnAppEntry(app: self, bundleIDs: ["com.asana.Asana"], urlSchemes: ["asana://"], displayName: "Asana")
        case .figma:
            return ReturnAppEntry(app: self, bundleIDs: ["com.figma.mirror"], urlSchemes: ["figma://"], displayName: "Figma")
        case .github:
            return ReturnAppEntry(app: self, bundleIDs: ["com.github.stormymac"], urlSchemes: ["github://"], displayName: "GitHub")
        case .workingCopy:
            return ReturnAppEntry(app: self, bundleIDs: ["com.appliedphasor.working-copy"], urlSchemes: ["working-copy://"], displayName: "Working Copy")
        case .termius:
            return ReturnAppEntry(app: self, bundleIDs: ["com.serverauditor.ssh.client"], urlSchemes: ["termius://"], displayName: "Termius")
        case .blinkShell:
            return ReturnAppEntry(app: self, bundleIDs: ["sh.blink.blinkshell"], urlSchemes: ["blinkshell://"], displayName: "Blink Shell")
        case .prompt:
            return ReturnAppEntry(app: self, bundleIDs: ["com.panic.Prompt3"], urlSchemes: ["prompt://"], displayName: "Prompt")
        case .runestone:
            return ReturnAppEntry(app: self, bundleIDs: ["dk.simonbs.Runestone"], urlSchemes: ["runestone://"], displayName: "Runestone")
        case .chatgpt:
            return ReturnAppEntry(app: self, bundleIDs: ["com.openai.chat"], urlSchemes: ["chatgpt://"], displayName: "ChatGPT")
        case .claude:
            return ReturnAppEntry(app: self, bundleIDs: ["com.anthropic.claude"], urlSchemes: ["claude://"], displayName: "Claude")
        case .perplexity:
            return ReturnAppEntry(app: self, bundleIDs: ["ai.perplexity.app"], urlSchemes: ["perplexity://"], displayName: "Perplexity")
        case .gemini:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.Gemini"], urlSchemes: ["googlegemini://"], displayName: "Gemini")
        case .grok:
            return ReturnAppEntry(app: self, bundleIDs: ["ai.x.grok"], urlSchemes: ["grok://"], displayName: "Grok")
        case .poe:
            return ReturnAppEntry(app: self, bundleIDs: ["com.quora.poe"], urlSchemes: ["poe://"], displayName: "Poe")
        case .microsoftCopilot:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.copilot"], urlSchemes: ["mscopilot://"], displayName: "Microsoft Copilot")
        case .chrome:
            return ReturnAppEntry(app: self, bundleIDs: ["com.google.chrome.ios"], urlSchemes: ["googlechrome://"], displayName: "Chrome")
        case .arcSearch:
            return ReturnAppEntry(app: self, bundleIDs: ["company.thebrowser.ArcMobile2"], urlSchemes: ["arc://"], displayName: "Arc Search")
        case .firefox:
            return ReturnAppEntry(app: self, bundleIDs: ["org.mozilla.ios.Firefox"], urlSchemes: ["firefox://"], displayName: "Firefox")
        case .edge:
            return ReturnAppEntry(app: self, bundleIDs: ["com.microsoft.msedge"], urlSchemes: ["microsoft-edge://"], displayName: "Edge")
        case .brave:
            return ReturnAppEntry(app: self, bundleIDs: ["com.brave.ios.browser"], urlSchemes: ["brave://"], displayName: "Brave")
        case .amazon:
            return ReturnAppEntry(app: self, bundleIDs: ["com.amazon.Amazon"], urlSchemes: ["com.amazon.mobile.shopping://"], displayName: "Amazon")
        case .uber:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ubercab.UberClient"], urlSchemes: ["uber://"], displayName: "Uber")
        case .airbnb:
            return ReturnAppEntry(app: self, bundleIDs: ["com.airbnb.app"], urlSchemes: ["airbnb://"], displayName: "Airbnb")
        case .duolingo:
            return ReturnAppEntry(app: self, bundleIDs: ["com.duolingo.DuolingoMobile"], urlSchemes: ["duolingo://"], displayName: "Duolingo")
        case .anki:
            return ReturnAppEntry(app: self, bundleIDs: ["com.ankisrs.ankimobile"], urlSchemes: ["anki://"], displayName: "Anki")
        case .readwiseReader:
            return ReturnAppEntry(app: self, bundleIDs: ["io.readwise.reader"], urlSchemes: ["readwise://"], displayName: "Readwise Reader")
        case .reeder:
            return ReturnAppEntry(app: self, bundleIDs: ["com.rizzi.reeder"], urlSchemes: ["reeder://"], displayName: "Reeder")
        case .onePassword:
            return ReturnAppEntry(app: self, bundleIDs: ["com.1password.1password", "com.agilebits.onepassword-ios", "com.agilebits.onepassword7-ios"], urlSchemes: ["onepassword://"], displayName: "1Password")
        case .bitwarden:
            return ReturnAppEntry(app: self, bundleIDs: ["com.8bit.bitwarden"], urlSchemes: ["bitwarden://"], displayName: "Bitwarden")
        case .raycast:
            return ReturnAppEntry(app: self, bundleIDs: ["com.raycast.ios"], urlSchemes: ["raycast://"], displayName: "Raycast")
        }
    }

    var bundleIDs: [String] { entry.bundleIDs }
    var urlSchemes: [String] { entry.urlSchemes }
    var displayName: String { entry.displayName }

    var urls: [URL] {
        entry.urlSchemes.compactMap { URL(string: $0) }
    }
}

/// Pure-Swift O(1) lookup and safety guardrails for mapping a source Bundle ID
/// to a known returnable app and its ordered list of public foreground URLs.
enum ReturnAppRegistry {
    static let excludedBundlePrefixes: [String] = [
        "com.ybbapp.mypeless"
    ]

    static let forbiddenSchemes: Set<String> = [
        "tel",
        "telprompt",
        "mailto",
        "javascript",
        "http",
        "https",
        "data",
        "file",
        "facetime",
        "facetime-audio"
    ]

    private static let bundleLookup: [String: KnownReturnApp] = {
        var map = [String: KnownReturnApp]()
        map.reserveCapacity(KnownReturnApp.allCases.count + 16)
        for app in KnownReturnApp.allCases {
            for rawID in app.bundleIDs {
                let key = rawID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
                if !key.isEmpty && map[key] == nil {
                    map[key] = app
                }
            }
        }
        return map
    }()

    static let allCount: Int = KnownReturnApp.allCases.count
    static let bundleIDCount: Int = bundleLookup.count

    static func isExcludedSelfBundleID(_ bundleID: String?) -> Bool {
        guard let raw = bundleID else { return false }
        let normalized = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !normalized.isEmpty else { return false }
        if let ownRaw = Bundle.main.bundleIdentifier?.trimmingCharacters(in: .whitespacesAndNewlines),
           !ownRaw.isEmpty {
            let ownHost = MypelessBundleIdentity.hostBaseID(from: ownRaw).lowercased()
            if normalized == ownHost || normalized.hasPrefix(ownHost + ".") {
                return true
            }
        }
        return excludedBundlePrefixes.contains { prefix in
            normalized == prefix || normalized.hasPrefix(prefix + ".") || normalized.hasPrefix(prefix)
        }
    }

    static func resolve(bundleID: String?) -> KnownReturnApp? {
        guard let raw = bundleID else { return nil }
        let normalized = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !normalized.isEmpty else { return nil }
        guard !isExcludedSelfBundleID(normalized) else { return nil }
        return bundleLookup[normalized]
    }

    static func urls(for app: KnownReturnApp) -> [URL] {
        app.urls.filter { url in
            guard let scheme = url.scheme?.lowercased(), !scheme.isEmpty else { return false }
            return !forbiddenSchemes.contains(scheme)
        }
    }
}

#if canImport(UIKit)
/// Captures `UIOpenURLContext.options.sourceApplication` (100% public UIKit API)
/// by gently wrapping the host app's `UIWindowSceneDelegate` URL entry points before
/// forwarding straight to the original implementation.
enum ReturnAppSourceCapture {
    private static let log = OSLog(
        subsystem: Bundle.main.bundleIdentifier ?? MypelessBundleIdentity.officialStableHostID,
        category: "ReturnApp"
    )
    private static let handledSchemes: Set<String> = [
        "mypeless-remote",
        "mypeless-remote-beta"
    ]

    private static let lock = NSLock()
    private static var installed = false
    private static var lastSourceBundleID: String?
    private static var lastCapturedAt: TimeInterval = 0

    static func installIfNeeded() {
        let shouldInstall: Bool = lock.withLock {
            if installed { return false }
            installed = true
            return true
        }
        guard shouldInstall else { return }

        let delegates = findMainBundleSceneDelegateClasses()
        for cls in delegates {
            wrapWillConnect(on: cls)
            wrapOpenURLContexts(on: cls)
        }
        os_log(
            "[ReturnApp] installed SceneDelegate capture hooks count=%{public}d",
            log: log,
            type: .info,
            delegates.count
        )
    }

    static func lastSourceBundleIDSnapshot() -> String? {
        lock.withLock { lastSourceBundleID }
    }

    static func recentSourceBundleID(maxAge: TimeInterval = 30) -> String? {
        lock.withLock {
            guard lastCapturedAt > 0,
                  Date().timeIntervalSince1970 - lastCapturedAt <= maxAge else {
                return nil
            }
            return lastSourceBundleID
        }
    }

    static func recentResolvedApp(maxAge: TimeInterval = 30) -> KnownReturnApp? {
        ReturnAppRegistry.resolve(bundleID: recentSourceBundleID(maxAge: maxAge))
    }

    static func openResolvedApp(_ app: KnownReturnApp, completion: @escaping (Bool) -> Void) {
        let candidateURLs = ReturnAppRegistry.urls(for: app)
        guard !candidateURLs.isEmpty else {
            DispatchQueue.main.async { completion(false) }
            return
        }

        func tryOpen(at index: Int) {
            guard index < candidateURLs.count else {
                completion(false)
                return
            }
            let url = candidateURLs[index]
            UIApplication.shared.open(url, options: [:]) { success in
                os_log(
                    "[ReturnApp] open target=%{public}@ url=%{public}@ success=%{public}@",
                    log: log,
                    type: .info,
                    app.rawValue,
                    url.absoluteString,
                    success ? "true" : "false"
                )
                if success {
                    completion(true)
                } else {
                    tryOpen(at: index + 1)
                }
            }
        }

        if Thread.isMainThread {
            tryOpen(at: 0)
        } else {
            DispatchQueue.main.async { tryOpen(at: 0) }
        }
    }

    // MARK: - SceneDelegate Discovery & Public-API Wrapping

    private static func findMainBundleSceneDelegateClasses() -> [AnyClass] {
        guard let executablePath = Bundle.main.executablePath, !executablePath.isEmpty else {
            return []
        }
        var count: UInt32 = 0
        guard let classNames = objc_copyClassNamesForImage(executablePath, &count) else {
            return []
        }
        defer { free(classNames) }

        var matches: [AnyClass] = []
        for index in 0..<Int(count) {
            let nameCStr = classNames[index]
            let name = String(cString: nameCStr)
            guard name == "SceneDelegate" || name.hasSuffix(".SceneDelegate") else {
                continue
            }
            // Pure C lookup and protocol check on main-image SceneDelegate only;
            // never enumerate or message unrelated system runtime classes.
            guard let cls: AnyClass = objc_lookUpClass(nameCStr) else {
                continue
            }
            if class_conformsToProtocol(cls, UIWindowSceneDelegate.self)
                || class_conformsToProtocol(cls, UISceneDelegate.self) {
                matches.append(cls)
            }
        }
        return matches
    }

    private static func wrapWillConnect(on cls: AnyClass) {
        let sel = #selector(UISceneDelegate.scene(_:willConnectTo:options:))
        guard let method = class_getInstanceMethod(cls, sel) else { return }
        typealias OrigFn = @convention(c) (AnyObject, Selector, UIScene, UISceneSession, UIScene.ConnectionOptions) -> Void
        let origIMP = method_getImplementation(method)
        let orig = unsafeBitCast(origIMP, to: OrigFn.self)
        let block: @convention(block) (AnyObject, UIScene, UISceneSession, UIScene.ConnectionOptions) -> Void = {
            target, scene, session, options in
            record(urlContexts: options.urlContexts)
            orig(target, sel, scene, session, options)
        }
        let newIMP = imp_implementationWithBlock(block)
        method_setImplementation(method, newIMP)
    }

    private static func wrapOpenURLContexts(on cls: AnyClass) {
        let sel = #selector(UISceneDelegate.scene(_:openURLContexts:))
        guard let method = class_getInstanceMethod(cls, sel) else { return }
        typealias OrigFn = @convention(c) (AnyObject, Selector, UIScene, NSSet) -> Void
        let origIMP = method_getImplementation(method)
        let orig = unsafeBitCast(origIMP, to: OrigFn.self)
        let block: @convention(block) (AnyObject, UIScene, NSSet) -> Void = {
            target, scene, contexts in
            record(objcURLContexts: contexts)
            orig(target, sel, scene, contexts)
        }
        let newIMP = imp_implementationWithBlock(block)
        method_setImplementation(method, newIMP)
    }

    private static func record(urlContexts: Set<UIOpenURLContext>) {
        for context in urlContexts {
            record(context: context)
        }
    }

    private static func record(objcURLContexts: NSSet) {
        for case let context as UIOpenURLContext in objcURLContexts {
            record(context: context)
        }
    }

    private static func record(context: UIOpenURLContext) {
        guard let scheme = context.url.scheme?.lowercased(),
              handledSchemes.contains(scheme) else {
            return
        }
        let rawSource = context.options.sourceApplication?
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let normalizedSource = (rawSource?.isEmpty == false) ? rawSource : nil
        let now = Date().timeIntervalSince1970
        lock.withLock {
            lastSourceBundleID = normalizedSource
            lastCapturedAt = now
        }
        let resolved = ReturnAppRegistry.resolve(bundleID: normalizedSource)
        os_log(
            "[ReturnApp] openURL url=%{public}@ sourceApplication=%{public}@ resolved=%{public}@",
            log: log,
            type: .info,
            context.url.absoluteString,
            normalizedSource ?? "<nil>",
            resolved?.rawValue ?? "<none>"
        )
    }
}
#endif
