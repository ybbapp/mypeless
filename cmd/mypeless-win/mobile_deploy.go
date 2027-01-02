package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
)

const appleDevicesStoreURL = "ms-windows-store://pdp/?productid=9NP83LWLPZ9K"

var openWinExternalURL = func(rawURL string) error {
	return mygo.Shell.OpenExternal(rawURL)
}

func winDeployErrorText(key string) string {
	switch strings.TrimPrefix(key, "mobileDeploy.") {
	case "":
		return ""
	case "auth2FARequired":
		return "需要双重认证，请重新登录 / Two-factor authentication required"
	case "authInvalid":
		return "Apple ID、密码或验证码不正确 / Invalid Apple ID, password, or code"
	case "authRequired":
		return "登录状态已失效，请重新登录 / Sign in again to continue"
	case "accountLocked":
		return "账号已被 Apple 临时锁定 / Account temporarily locked by Apple"
	case "anisetteUnavailable":
		return "签名服务暂不可用，请稍后重试或填写自定义地址 / Signing server unavailable"
	case "anisetteResync":
		return "签名验证同步失败，请稍后重试 / Signing sync failed, retry later"
	case "gsaRateLimited":
		return "Apple 请求过于频繁，请稍后再试 / Too many requests to Apple, try later"
	case "usbmuxUnavailable":
		return "未检测到 Apple 设备连接服务，请先安装《Apple 设备》 / Install Apple Devices first"
	case "deviceUnpaired":
		return "请在手机上点击「信任此电脑」 / Trust this computer on iPhone"
	case "deviceLocked":
		return "请先解锁手机后重试 / Unlock your iPhone and retry"
	case "developerMode":
		return "请在 iPhone「设置 → 隐私与安全性」中开启开发者模式 / Enable Developer Mode on iPhone"
	case "appIDLimit":
		return "该免费 Apple ID 的应用名额已达上限 / Free Apple ID App ID limit reached"
	case "certLimit":
		return "该账号的开发证书数量已达上限 / Development certificate limit reached"
	case "cooldown":
		return "请稍后重试续签 / Try renewing again later"
	case "offline":
		return "请重新连接设备 / Reconnect the device"
	case "denied":
		return "请先确认副账号风险提示或检查设备设置 / Confirm risk notice or check device"
	case "invalid":
		return "请检查输入内容格式 / Check your input"
	default:
		return "操作失败，请检查设备连接后重试 / Action failed, check connection and retry"
	}
}

func mobileDeployPanel(ctx context.Context, svc mobiledeploy.Service) {
	if svc == nil {
		return
	}
	view := ui.Current()
	snap := ui.NewSignalFunc(svc.Snapshot(), nil)
	events := svc.Watch(ctx)
	go func() {
		for range events {
			next := svc.Snapshot()
			view.Post(func() {
				if ctx.Err() == nil {
					snap.Set(next)
				}
			})
		}
	}()

	expanded := ui.NewSignal(false)
	pending := ui.NewSignal(false)
	loginRunning := ui.NewSignal(false)
	twoFABusy := ui.NewSignal(false)
	showAdvanced := ui.NewSignal(false)
	altIDConfirmed := ui.NewSignal(false)
	email := ui.NewSignal("")
	password := ui.NewSignal("")
	saveCreds := ui.NewSignal(false)
	savePwdMode := ui.NewSignal(false)
	savePwd := ui.NewSignal("")
	anisetteURL := ui.NewSignal(snap.Peek().Headless.AnisetteURL)
	twoFACode := ui.NewSignal("")
	feedback := ui.NewSignal("")

	busy := func() bool { return pending.Get() || loginRunning.Get() || snap.Get().Busy }
	jobCtx := context.WithoutCancel(ctx)

	perform := func(action func() error) {
		if pending.Peek() {
			return
		}
		feedback.Set("")
		pending.Set(true)
		go func() {
			err := action()
			next := svc.Snapshot()
			view.Post(func() {
				if ctx.Err() != nil {
					return
				}
				pending.Set(false)
				snap.Set(next)
				if err != nil {
					feedback.Set(winDeployErrorText(err.Error()))
				}
			})
		}()
	}

	ui.Column().Style(
		style.Width(style.Fill),
		style.Padding(12),
		style.Gap(8),
		style.Radius(10),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Background(style.Palette.Surface),
	).Children(func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
			style.Wrap(true),
		).Children(func() {
			ui.Text("手机自动更新 / Mobile updates").Style(style.FontSize(13), style.FontWeight(style.Semibold))
			ui.Row().Style(style.Gap(6)).Children(func() {
				ui.Button("刷新设备 / Refresh").
					Label("刷新设备 / Refresh").
					Disabled(busy).
					OnClick(func() { perform(func() error { return svc.Discover(jobCtx) }) })
				ui.DynamicOn(expanded.Get, func(open bool) {
					label := "展开更新 / Show"
					if open {
						label = "收起更新 / Hide"
					}
					ui.Button(label).Label(label).OnClick(func() { expanded.Set(!open) })
				})
			})
		})

		ui.Show(func() bool {
			mux := snap.Get().Headless.USBMux
			return mux.Checked && !mux.Available
		}, func() {
			ui.Column().Style(
				style.Width(style.Fill),
				style.Padding(10),
				style.Gap(6),
				style.Radius(8),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Warning),
			).Children(func() {
				ui.Text("需先安装《Apple 设备》/ Install Apple Devices").Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
				ui.Text("Windows 连接 iPhone 需先从 Microsoft Store 安装《Apple 设备 / Apple Devices》。").
					Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
				ui.PrimaryButton("安装《Apple 设备》/ Open Microsoft Store").
					Label("安装《Apple 设备》/ Open Microsoft Store").
					OnClick(func() {
						if err := openWinExternalURL(appleDevicesStoreURL); err != nil {
							feedback.Set("无法打开 Microsoft Store，请手动搜索「Apple 设备」 / Open Microsoft Store manually")
						}
					})
			})
		})

		ui.Show(func() bool { return snap.Get().ErrorKey != "" }, func() {
			ui.Text(func() string { return winDeployErrorText(snap.Get().ErrorKey) }).
				Style(style.FontSize(11.5), style.TextColor(style.Palette.Danger))
		})
		ui.Show(func() bool { return feedback.Get() != "" }, func() {
			ui.Text(feedback.Get).Style(style.FontSize(11.5), style.TextColor(style.Palette.Danger))
		})

		ui.Show(expanded.Get, func() {
			// Helper status / download progress
			ui.DynamicOn(func() mobiledeploy.HelperStatus { return snap.Get().Headless.Helper }, func(h mobiledeploy.HelperStatus) {
				switch h.State {
				case "downloading":
					ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
						ui.Text(fmt.Sprintf("正在下载签名组件（%d%%）/ Downloading signing component (%d%%)", h.Progress, h.Progress)).
							Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
						ui.ProgressBar(float64(h.Progress) / 100.0)
					})
				case "verifying":
					ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
						ui.Text("正在校验签名组件… / Verifying signing component…").
							Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
						ui.ProgressBar(-1.0)
					})
				case "error":
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
						errText := winDeployErrorText(h.ErrorKey)
						if errText == "" {
							errText = "签名组件下载或校验失败 / Signing component setup failed"
						}
						ui.Text(errText).Style(style.FontSize(11.5), style.TextColor(style.Palette.Danger), style.Grow(1))
						ui.Button("重试 / Retry").Label("重试下载 / Retry download").Disabled(busy).OnClick(func() {
							perform(func() error { return svc.EnsureHelper(jobCtx) })
						})
					})
				}
			})

			// Pending 2FA challenge (interactive even while Busy == true)
			ui.DynamicOn(func() string {
				ch := snap.Get().Headless.Pending2FA
				if ch == nil {
					return ""
				}
				return ch.Method + "|" + ch.LastError + "|" + strconv.Itoa(len(ch.Numbers))
			}, func(key string) {
				if key == "" {
					return
				}
				ch := snap.Peek().Headless.Pending2FA
				if ch == nil {
					return
				}
				send2FA := func(sub mobiledeploy.TwoFactorSubmission) {
					if twoFABusy.Peek() {
						return
					}
					feedback.Set("")
					twoFABusy.Set(true)
					go func() {
						err := svc.SubmitHeadless2FA(jobCtx, sub)
						if sub.Action == "abort" {
							_ = svc.CancelHeadlessLogin()
						}
						next := svc.Snapshot()
						view.Post(func() {
							if ctx.Err() != nil {
								return
							}
							twoFABusy.Set(false)
							snap.Set(next)
							if sub.Action == "submit_code" && err == nil {
								twoFACode.Set("")
							}
							if err != nil {
								feedback.Set(winDeployErrorText(err.Error()))
							}
						})
					}()
				}
				ui.Column().Style(
					style.Width(style.Fill),
					style.Padding(10),
					style.Gap(6),
					style.Radius(8),
					style.BorderWidth(1),
					style.BorderColor(style.Palette.Accent),
				).Children(func() {
					ui.Text("双重认证 / Two-factor verification").Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
					if ch.LastError != "" {
						ui.Text(winDeployErrorText(ch.LastError)).Style(style.FontSize(11.5), style.TextColor(style.Palette.Danger))
					}
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.TextInput(twoFACode).
							Placeholder("6 位验证码 / 6-digit code").
							Label("双重认证验证码 / 2FA code").
							Style(style.Grow(1)).
							Disabled(twoFABusy.Get)
						ui.PrimaryButton("验证 / Verify").
							Label("验证 / Verify").
							Disabled(func() bool { return twoFABusy.Get() || len(strings.TrimSpace(twoFACode.Get())) != 6 }).
							OnClick(func() {
								send2FA(mobiledeploy.TwoFactorSubmission{Action: "submit_code", Code: strings.TrimSpace(twoFACode.Peek())})
							})
					})
					ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
						for _, num := range ch.Numbers {
							n := num
							display := n.NumberWithDialCode
							if display == "" && n.LastTwoDigits != "" {
								display = "••" + n.LastTwoDigits
							}
							label := "短信 " + display
							ui.Button(label).Label(label).Disabled(twoFABusy.Get).OnClick(func() {
								send2FA(mobiledeploy.TwoFactorSubmission{Action: "send_sms", NumberID: n.ID})
							})
						}
						if ch.Method != "trusted_device" {
							ui.Button("受信任设备 / Trusted device").Label("受信任设备 / Trusted device").Disabled(twoFABusy.Get).OnClick(func() {
								send2FA(mobiledeploy.TwoFactorSubmission{Action: "send_to_devices"})
							})
						}
						ui.Button("重发 / Resend").Label("重发 / Resend").Disabled(twoFABusy.Get).OnClick(func() {
							send2FA(mobiledeploy.TwoFactorSubmission{Action: "resend_code"})
						})
						ui.Button("取消 / Cancel").Label("取消登录 / Cancel sign-in").Disabled(twoFABusy.Get).OnClick(func() {
							send2FA(mobiledeploy.TwoFactorSubmission{Action: "abort"})
						})
					})
				})
			})

			// Headless account section
			ui.DynamicOn(func() string {
				h := snap.Get().Headless
				if h.Account == nil {
					return "signed_out"
				}
				return fmt.Sprintf("in|%s|%s|%t|%t", h.Account.Email, h.Account.TeamID, h.Account.NeedsReauth, h.SaveCredentials)
			}, func(key string) {
				h := snap.Peek().Headless
				if h.Account != nil && !h.Account.NeedsReauth {
					ui.Column().Style(
						style.Width(style.Fill),
						style.Padding(10),
						style.Gap(6),
						style.Radius(8),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
					).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
							ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
								ui.Text("免 Xcode 账号 / No-Xcode account").Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
								team := h.Account.TeamID
								if h.Account.TeamName != "" {
									team = h.Account.TeamName + " · " + team
								}
								ui.Text(h.Account.Email + " · " + team).Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
							})
							ui.Button("退出登录 / Sign out").Label("退出登录 / Sign out").Disabled(busy).OnClick(func() {
								savePwdMode.Set(false)
								savePwd.Set("")
								perform(func() error { return svc.LogoutHeadless(jobCtx) })
							})
						})
						savedSig := ui.NewSignal(h.SaveCredentials)
						ui.Switch(savedSig, "保存副账号凭据以自动 7 天续签 / Auto 7-day renewal").
							Label("保存副账号凭据以自动 7 天续签 / Auto 7-day renewal").
							Disabled(busy)
						ui.Effect(func() {
							on := savedSig.Get()
							if on == h.SaveCredentials {
								return
							}
							if !on {
								savePwdMode.Set(false)
								perform(func() error { return svc.SetSaveHeadlessCredentials(jobCtx, false, "") })
							} else {
								savePwdMode.Set(true)
							}
						})
						ui.Show(savePwdMode.Get, func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.TextInput(savePwd).Password(true).Placeholder("输入副账号密码 / Password").Label("保存凭据密码 / Save credential password").Style(style.Grow(1)).Disabled(busy)
								ui.PrimaryButton("保存 / Save").Label("保存凭据 / Save credentials").Disabled(func() bool { return busy() || savePwd.Get() == "" }).OnClick(func() {
									pwd := savePwd.Peek()
									savePwd.Set("")
									savePwdMode.Set(false)
									perform(func() error { return svc.SetSaveHeadlessCredentials(jobCtx, true, pwd) })
								})
								ui.Button("取消 / Cancel").Label("取消 / Cancel").OnClick(func() {
									savePwd.Set("")
									savePwdMode.Set(false)
									savedSig.Set(false)
								})
							})
						})
					})
				} else {
					ui.Column().Style(
						style.Width(style.Fill),
						style.Padding(10),
						style.Gap(6),
						style.Radius(8),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
					).Children(func() {
						ui.Text("免 Xcode Apple ID 绑定 / No-Xcode Apple ID").Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
						if h.Account != nil && h.Account.NeedsReauth {
							ui.Text("会话已过期，请重新验证副账号 / Session expired, sign in again").Style(style.FontSize(11.5), style.TextColor(style.Palette.Warning))
						}
						ui.Checkbox(altIDConfirmed, "我已了解风险，将使用专用副 Apple ID（勿用主账号）/ Use a dedicated secondary Apple ID").
							Label("我已了解风险，将使用专用副 Apple ID / Confirm secondary Apple ID").
							Disabled(busy)
						ui.TextInput(email).Placeholder("secondary@example.com").Label("Apple ID 邮箱 / Email").Style(style.Width(style.Fill)).Disabled(busy)
						ui.TextInput(password).Password(true).Placeholder("密码 / Password").Label("Apple ID 密码 / Password").Style(style.Width(style.Fill)).Disabled(busy)
						ui.Switch(saveCreds, "保存副账号凭据到系统凭据库，支持 7 天自动续签 / Save credentials for 7-day auto renewal").
							Label("保存副账号凭据 / Save secondary credentials").
							Disabled(busy)
						ui.PrimaryButton("登录并绑定 / Sign in").
							Label("登录并绑定 / Sign in").
							Disabled(func() bool {
								return !altIDConfirmed.Get() || busy() || strings.TrimSpace(email.Get()) == "" || password.Get() == ""
							}).
							OnClick(func() {
								if loginRunning.Peek() {
									return
								}
								req := mobiledeploy.HeadlessLoginRequest{
									Email:                 strings.TrimSpace(email.Peek()),
									Password:              password.Peek(),
									AnisetteURL:           strings.TrimSpace(anisetteURL.Peek()),
									SaveCredentials:       saveCreds.Peek(),
									AcknowledgedAltIDRisk: altIDConfirmed.Peek(),
								}
								feedback.Set("")
								loginRunning.Set(true)
								go func() {
									err := svc.StartHeadlessLogin(jobCtx, req)
									req.Password = ""
									next := svc.Snapshot()
									view.Post(func() {
										if ctx.Err() != nil {
											return
										}
										loginRunning.Set(false)
										password.Set("")
										snap.Set(next)
										if err != nil {
											feedback.Set(winDeployErrorText(err.Error()))
										}
									})
								}()
							})
					})
				}
			})

			// Collapsible Advanced (custom signing server URL)
			ui.Button(func() string {
				if showAdvanced.Get() {
					return "收起高级设置 / Hide advanced"
				}
				return "高级设置 / Advanced"
			}).Label("高级设置 / Advanced").OnClick(func() { showAdvanced.Set(!showAdvanced.Peek()) })

			ui.Show(showAdvanced.Get, func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.TextInput(anisetteURL).
						Placeholder("留空默认使用社区节点 / Blank for default").
						Label("自定义签名服务地址 / Custom signing server URL").
						Style(style.Grow(1)).
						Disabled(busy)
					ui.Button("保存地址 / Save URL").Label("保存地址 / Save URL").Disabled(busy).OnClick(func() {
						url := strings.TrimSpace(anisetteURL.Peek())
						perform(func() error { return svc.SetAnisetteURL(url) })
					})
				})
			})

			// Devices list
			ui.DynamicOn(func() uint64 { return snap.Get().Revision }, func(uint64) {
				s := snap.Peek()
				if len(s.Devices) == 0 {
					ui.Text("连接手机后点击「刷新设备」 / Connect your phone and refresh").
						Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
					return
				}
				for _, dev := range s.Devices {
					d := dev
					shortID := d.ID[max(0, len(d.ID)-4):]
					modeTag := ""
					if d.Platform == mobiledeploy.IOS && d.Binding != nil {
						if d.Binding.EffectiveMode() == mobiledeploy.IOSModeHeadless {
							modeTag = " · 免 Xcode"
						} else {
							modeTag = " · Xcode Pro"
						}
					}
					statusLabel := "离线"
					if d.Online {
						statusLabel = "在线"
					}
					ui.Column().Style(
						style.Width(style.Fill),
						style.Padding(8, 10),
						style.Gap(4),
						style.Radius(8),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
					).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6)).Children(func() {
							ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
								ui.Text(d.Name + modeTag).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
								ui.Text(fmt.Sprintf("%s · 尾号 %s · %s", strings.ToUpper(d.Platform), shortID, statusLabel)).
									Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
							})
							managedSig := ui.NewSignal(d.Managed)
							ui.Switch(managedSig, "托管 "+shortID).Label("托管 "+shortID).Disabled(func() bool { return busy() || (!d.Managed && !d.Online) })
							ui.Effect(func() {
								on := managedSig.Get()
								if on != d.Managed {
									perform(func() error {
										if on && d.Platform == mobiledeploy.IOS && d.Role != "watch" && d.Binding == nil && len(d.Candidates) == 1 {
											if err := svc.BindIdentity(d.Platform, d.ID, &d.Candidates[0].Binding); err != nil {
												return err
											}
										}
										return svc.SetManaged(d.Platform, d.ID, on)
									})
								}
							})
						})
						if d.Platform == mobiledeploy.IOS && d.Role != "watch" && d.Online {
							for _, cand := range d.Candidates {
								b := cand.Binding
								if d.Binding != nil && *d.Binding == b || d.Binding == nil && len(d.Candidates) == 1 && !d.Managed {
									continue
								}
								label := fmt.Sprintf("绑定免 Xcode · %s (%s)", b.TeamID, b.AccountID)
								ui.Button(label).Label(label).Disabled(busy).OnClick(func() {
									perform(func() error { return svc.BindIdentity(d.Platform, d.ID, &b) })
								})
							}
						}
						switch d.Status {
						case "checking":
							ui.Text("检查中 / Checking").Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
						case "verified", "installed":
							ui.Text("已安装 / Installed").Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
						case "updatedWithoutRenewal":
							ui.Text("已更新，但未能延长签名 / Installed without extending signature").Style(style.FontSize(11.5), style.TextColor(style.Palette.Warning))
						}
						if d.ErrorKey != "" {
							ui.Text(winDeployErrorText(d.ErrorKey)).Style(style.FontSize(11.5), style.TextColor(style.Palette.Danger))
						}
					})
				}
			})

			targets := func() []string {
				var ids []string
				for _, d := range snap.Get().Devices {
					if d.Managed {
						ids = append(ids, d.Platform+":"+d.ID)
					}
				}
				return ids
			}
			ui.PrimaryButton("立即检查并安装/续签 / Run now").
				Label("立即检查并安装/续签 / Run now").
				Disabled(func() bool { return busy() || len(targets()) == 0 }).
				OnClick(func() {
					ids := targets()
					perform(func() error { return svc.RunNow(jobCtx, ids) })
				})
		})
	})
}
