# Mypeless iPhone 临时试用

正式分发上线前，用自己的免费 Apple 账户安装。**每次签名最多有效 7 天**，到期后需重新签名安装。

## 第一次安装

Mac 和 iPhone 连同一 Wi-Fi，准备一根数据线。把本页发给能操作这台 Mac 的 Agent，附上这句话：

> 请按这份指南帮我安装并配对 Mypeless。选择兼容的最新正式版，用我的 Personal Team 给预编译 IPA 签名。需要登录或授权时叫我，完成后自动继续，直到手机能启动、Mac 能收到声音。

1. **Mac**　首次打开 Xcode 时同意协议，保留必选组件。有 iPhoneOS SDK 就可跳过模拟器。在 Settings → Apple Accounts 登录自己的 Apple 账户。密码和验证码只在本机输入。
2. **iPhone**　首次用线连接，解锁并信任电脑。按提示开启「设置 → 隐私与安全性 → 开发者模式」。若启动被拦，在「设置 → 通用 → VPN 与设备管理」核对并信任自己的开发者账户。
3. **配对**　Mac 点「扫码试试」，手机扫码，允许本地网络和麦克风权限，在 Mac 确认后试说一句。

## 更新与续签

到期前一天，把这句话发给 Agent：

> 帮我续签 Mypeless，有兼容的新版本就一起更新。沿用原来的个人团队和应用标识，覆盖安装后确认主程序和键盘的有效期是否延长，告诉我下次到期日。

> [!TIP]
> 如果希望尽量无感更新，可以考虑让 Agent 在 Mac 上配置每小时检查一次新版本，发现新版并能连上 iPhone 时再自动签名安装。遇到解锁或授权提示时，仍需本人确认。

<details>
<summary>给 Agent 的安装与排障要点</summary>

- **安装包**　从 [GitHub Releases](https://github.com/ybbapp/mypeless/releases) 选匹配 Mac 架构的桌面包和带键盘的 IPA，校验 SHA-256。跳过 Apple Watch，无需编译项目源码。
- **Xcode**　复用已有安装或下载。优先用 App Store，明确失败或 60 秒仍未开始下载时，补齐 xcodes 和 aria2，在本机终端用 xcodes 安装兼容正式版。工具路径仍指向 CommandLineTools 时，设置 `export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer`。
- **签名**　从 `IDEProvisioningTeamByIdentifier` 选唯一的免费团队，多项时请本人确认。Bundle ID 在 Apple 全网唯一，免费个人团队重签预编译 IPA 时**务必按自己的 `DEVELOPMENT_TEAM` 小写派生专属标识**（如 `com.ybbapp.mypeless.<team小写>.remote` 与 `com.ybbapp.mypeless.<team小写>.remote.keyboard`），重签时同步更新主程序与键盘的 `Info.plist`（`CFBundleIdentifier`）和 `keychain-access-groups`（共享组改为 `<AppIDPrefix>.<宿主BundleID>.ime.config`），避免与官方或其他用户触发 `9401` 冲突。用临时工程指定 `DEVELOPMENT_TEAM` 分别申请描述文件，先签键盘再签主程序。源码构建脚本会自动按免费团队派生；维护者如需锁定默认标识，可通过环境变量 `IOS_BUNDLE_ID` 或本机 `~/.config/mypeless/ios-signing.env` 配置。SSH 报 `User interaction is not allowed` 时，改在解锁后的 Mac 本机终端执行。
- **续签防假续期**　到期前 1～2 天续签时，Xcode 只要发现本地仍有未过期 `.mobileprovision` 就会直接复用而不延长有效期。应先备份并移出匹配当前 Bundle ID 的旧临期 `.mobileprovision`（`~/Library/Developer/Xcode/UserData/Provisioning Profiles/` 及旧目录 `~/Library/MobileDevice/Provisioning Profiles/`），再调用 `xcodebuild -allowProvisioningUpdates` 获取新描述文件；失败则回滚备份，以免误丢可用签名或拖到过期瞬间撞上 `9401` 冷却期。
- **验证**　用 `xcrun devicectl list devices` 确认目标手机可达，安装后验证启动。以主程序和键盘中较早的到期日为准。Mac 听写异常用 `Mypeless doctor` 检查权限。

实测已通过个人签名、有线安装和启动。自动更新、无线部署、覆盖后保留配对及续签延期仍待实测。

</details>
