package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/model"
)

func renderLoginOverlay(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks) {
	activeGroupID := ui.NewSignal("")
	activeProviderID := ui.NewSignal("")

	ui.Dynamic(func() {
		// React to LoginTargetID changes even when OverlayLogin stays open.
		target := ""
		if store.LoginTargetID != nil {
			target = strings.TrimSpace(store.LoginTargetID.Get())
		}
		if target != "" {
			if spec, ok := auth.LookupProvider(target); ok {
				renderUnifiedLoginDialog(tok, store, cb, spec, func() {
					store.LoginTargetID.Set("")
					activeProviderID.Set("")
				})
				return
			}
			for _, g := range auth.LoginGroups() {
				if strings.EqualFold(g.ID, target) {
					if len(g.Members) == 1 {
						renderUnifiedLoginDialog(tok, store, cb, g.Members[0], func() {
							store.LoginTargetID.Set("")
							activeProviderID.Set("")
						})
					} else {
						renderLoginGroupSheet(tok, store, g, func() {
							store.LoginTargetID.Set("")
							activeGroupID.Set("")
						}, func(memberID string) {
							store.LoginTargetID.Set(memberID)
						})
					}
					return
				}
			}
		}

		pid := activeProviderID.Get()
		if pid != "" {
			if spec, ok := auth.LookupProvider(pid); ok {
				renderUnifiedLoginDialog(tok, store, cb, spec, func() {
					activeProviderID.Set("")
				})
				return
			}
		}

		gid := activeGroupID.Get()
		if gid != "" {
			for _, g := range auth.LoginGroups() {
				if g.ID == gid {
					renderLoginGroupSheet(tok, store, g, func() {
						activeGroupID.Set("")
					}, func(memberID string) {
						activeProviderID.Set(memberID)
					})
					return
				}
			}
		}

		// Top-level dynamic provider catalog from auth.LoginGroups().
		renderOverlaySheet(tok, OverlaySheetOptions{
			Title:             "登录模型服务",
			SearchPlaceholder: "搜索服务商或登录方式…",
			Query:             store.OverlayQuery,
			Mobile:            store.MobilePreview,
			OnClose:           store.CloseOverlay,
			Body: func(isMobile bool) {
				ui.Dynamic(func() {
					_ = store.AuthVersion.Get()
					q := store.OverlayQuery.Get()
					groups := auth.LoginGroups()

					var visible []auth.ProviderGroup
					for _, g := range groups {
						hay := g.Title + " " + g.ID
						for _, m := range g.Members {
							hay += " " + m.Name + " " + m.Subtitle + " " + string(m.AuthKind)
						}
						if fuzzyMatch(hay, q) {
							visible = append(visible, g)
						}
					}
					if len(visible) == 0 {
						ui.Text("无匹配服务商").Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextPlaceholder),
							s.Padding(float32(tok.Spacing12)),
						)
						return
					}

					renderOverlayGroupHeader(tok, "服务商", len(visible))
					for _, g := range visible {
						grp := g
						var bestOrigin auth.Origin
						for _, m := range grp.Members {
							orig := store.ProviderOriginOf(m.ID)
							if orig != auth.OriginNone {
								if bestOrigin == auth.OriginNone || orig == auth.OriginOAuth || orig == auth.OriginAPIKey {
									bestOrigin = orig
								}
							}
						}
						badge, tone := originBadgeLabelAndTone(bestOrigin)
						subtitle := ""
						meta := ""
						icon := lucide.Key()
						if len(grp.Members) == 1 {
							m := grp.Members[0]
							subtitle = m.Subtitle
							icon = authKindIcon(m.AuthKind)
						} else {
							var kinds []string
							for _, m := range grp.Members {
								kinds = append(kinds, shortAuthKindLabel(m.AuthKind))
							}
							subtitle = strings.Join(dedupStrings(kinds), " / ")
							meta = fmt.Sprintf("%d 种方式", len(grp.Members))
							icon = lucide.Globe()
						}
						renderSheetRow(tok, SheetRowOptions{
							Key:       "login-group:" + grp.ID,
							Icon:      icon,
							Title:     grp.Title,
							Subtitle:  subtitle,
							Badge:     badge,
							BadgeTone: tone,
							Meta:      meta,
							Mobile:    isMobile,
							OnClick: func() {
								if len(grp.Members) == 1 {
									activeProviderID.Set(grp.Members[0].ID)
								} else {
									activeGroupID.Set(grp.ID)
								}
							},
						})
					}
				})
			},
		})
	})
}

func renderLoginGroupSheet(tok tokens.Tokens, store *ChatStore, grp auth.ProviderGroup, onBack func(), onPick func(string)) {
	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:     grp.Title,
		Mobile:    store.MobilePreview,
		OnClose:   store.CloseOverlay,
		BackLabel: "返回",
		OnBack:    onBack,
		Body: func(isMobile bool) {
			ui.Dynamic(func() {
				_ = store.AuthVersion.Get()
				renderOverlayGroupHeader(tok, "选择登录方式", len(grp.Members))
				for _, m := range grp.Members {
					spec := m
					badge, tone := originBadgeLabelAndTone(store.ProviderOriginOf(spec.ID))
					renderSheetRow(tok, SheetRowOptions{
						Key:       "login-member:" + spec.ID,
						Icon:      authKindIcon(spec.AuthKind),
						Title:     spec.Name,
						Subtitle:  spec.Subtitle,
						Badge:     badge,
						BadgeTone: tone,
						Mobile:    isMobile,
						OnClick: func() {
							onPick(spec.ID)
						},
					})
				}
			})
		},
	})
}

func renderUnifiedLoginDialog(tok tokens.Tokens, store *ChatStore, cb ChatCallbacks, spec auth.ProviderSpec, onBack func()) {
	stageMsg := ui.NewSignal("")
	errMsg := ui.NewSignal("")
	busy := ui.NewSignal(false)
	done := ui.NewSignal(false)

	// Shared / kind-specific draft signals.
	keyDraft := ui.NewSignal("")
	manualInput := ui.NewSignal("")
	authURLSig := ui.NewSignal("")
	userCodeSig := ui.NewSignal("")
	verifyURISig := ui.NewSignal("")
	customURL := ui.NewSignal(spec.DefaultBaseURL)
	customDialect := ui.NewSignal(string(spec.Dialect))
	customModel := ui.NewSignal(spec.DefaultModel)

	renderUICtx := tryCurrentUIContext()
	makePostUI := func() func(func()) {
		ctx := tryCurrentUIContext()
		if ctx == nil {
			ctx = renderUICtx
		}
		return func(fn func()) {
			if fn == nil {
				return
			}
			if ctx != nil {
				ctx.Post(fn)
				return
			}
			fn()
		}
	}

	var activePKCE *auth.PKCEFlow
	var cancelDevice context.CancelFunc
	ui.OnCleanup(func() {
		if activePKCE != nil {
			activePKCE.Cancel()
		}
		if cancelDevice != nil {
			cancelDevice()
		}
	})

	finishLogin := func(modelID string) {
		store.BumpAuthVersion()
		adopted := store.AdoptProviderDefaultModel(spec.ID, false)
		if modelID != "" {
			store.SelectModel(modelID)
			adopted = modelID
		}
		if adopted != "" && cb.OnSelectModel != nil {
			cb.OnSelectModel(adopted)
		}
		done.Set(true)
		busy.Set(false)
		errMsg.Set("")
		stageMsg.Set("已连接并保存加密凭据")
		store.GlobalStatus.Set("已登录 " + spec.Name)
	}

	saveAndVerifyAPIKey := func() {
		raw := strings.TrimSpace(keyDraft.Peek())
		if raw == "" {
			errMsg.Set("请输入 API 密钥")
			return
		}
		as := store.AuthStore()
		if as == nil {
			// Fallback to session memory if disk store unavailable.
			store.SetAPIKey(raw)
			keyDraft.Set("")
			finishLogin(spec.DefaultModel)
			return
		}
		busy.Set(true)
		errMsg.Set("")
		stageMsg.Set("正在加密保存密钥…")
		postUI := makePostUI()
		go func() {
			if err := as.SaveAPIKey(spec.ID, raw, spec.Name); err != nil {
				msg := err.Error()
				postUI(func() {
					errMsg.Set(msg)
					busy.Set(false)
				})
				return
			}
			postUI(func() {
				keyDraft.Set("")
				stageMsg.Set("正在校验连接…")
			})
			if cred, ok := as.Resolve(context.Background(), spec.ID); ok {
				if err := auth.ValidateCredential(context.Background(), cred); err != nil {
					as.SetStatus(spec.ID, auth.StatusInvalid, err.Error())
					msg := "密钥已保存（在线校验暂未通过：" + err.Error() + "）"
					postUI(func() {
						stageMsg.Set(msg)
						store.BumpAuthVersion()
						adopted := store.AdoptProviderDefaultModel(spec.ID, false)
						if adopted != "" && cb.OnSelectModel != nil {
							cb.OnSelectModel(adopted)
						}
						busy.Set(false)
						done.Set(true)
					})
					return
				}
				as.SetStatus(spec.ID, auth.StatusValid, "ok")
			}
			postUI(func() {
				finishLogin(spec.DefaultModel)
			})
		}()
	}

	startPKCE := func() {
		if busy.Peek() && activePKCE != nil {
			if u := authURLSig.Peek(); u != "" {
				_ = auth.OpenBrowser(u)
			}
			return
		}
		busy.Set(true)
		errMsg.Set("")
		stageMsg.Set("正在启动本地回环授权…")
		postUI := makePostUI()
		flow, err := auth.StartPKCEFlow(context.Background(), spec, auth.PKCECallbacks{
			OnAuthURL: func(authURL, _ string) {
				u := authURL
				postUI(func() { authURLSig.Set(u) })
				_ = auth.OpenBrowser(authURL)
			},
			OnProgress: func(st string) {
				msg := st
				postUI(func() { stageMsg.Set(msg) })
			},
		})
		if err != nil {
			errMsg.Set(err.Error())
			busy.Set(false)
			return
		}
		activePKCE = flow
		go func() {
			tokRes, err := flow.Wait(context.Background())
			if err != nil {
				postUI(func() {
					if err != context.Canceled {
						errMsg.Set(err.Error())
					}
					busy.Set(false)
				})
				return
			}
			if as := store.AuthStore(); as != nil {
				if serr := as.SaveOAuth(spec.ID, tokRes, spec.DefaultBaseURL, spec.Dialect, spec.DefaultModel); serr != nil {
					msg := serr.Error()
					postUI(func() {
						errMsg.Set(msg)
						busy.Set(false)
					})
					return
				}
				as.SetStatus(spec.ID, auth.StatusValid, "oauth")
			}
			postUI(func() {
				finishLogin(spec.DefaultModel)
			})
		}()
	}

	submitManualPKCE := func() {
		val := strings.TrimSpace(manualInput.Peek())
		if val == "" {
			errMsg.Set("请粘贴回调链接、授权码或 Setup Token")
			return
		}
		// Support Anthropic sk-ant-oat* setup token pasted directly without browser flow.
		if strings.HasPrefix(val, "sk-ant-oat") || strings.HasPrefix(val, "sk-ant-") {
			if as := store.AuthStore(); as != nil {
				if err := as.SaveAPIKey(spec.ID, val, spec.Name); err != nil {
					errMsg.Set(err.Error())
					return
				}
			} else {
				store.SetAPIKey(val)
			}
			manualInput.Set("")
			finishLogin(spec.DefaultModel)
			return
		}
		if activePKCE == nil {
			errMsg.Set("请先点击「打开浏览器登录」发起授权，或直接粘贴 Setup Token")
			return
		}
		busy.Set(true)
		errMsg.Set("")
		postUI := makePostUI()
		flow := activePKCE
		go func() {
			if err := flow.SubmitManualRedirect(val); err != nil {
				msg := err.Error()
				postUI(func() {
					errMsg.Set(msg)
					busy.Set(false)
				})
			}
		}()
	}

	startDevice := func() {
		if cancelDevice != nil {
			if u := verifyURISig.Peek(); u != "" {
				_ = auth.OpenBrowser(u)
			}
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancelDevice = cancel
		busy.Set(true)
		errMsg.Set("")
		stageMsg.Set("正在申请设备配对码…")
		postUI := makePostUI()
		go func() {
			tokRes, err := auth.StartDeviceCodeFlow(ctx, spec, auth.DeviceCodeCallbacks{
				OnDeviceCode: func(info auth.DeviceCodeInfo) {
					code := info.UserCode
					targetURL := info.VerificationURIComplete
					if targetURL == "" {
						targetURL = info.VerificationURI
					}
					postUI(func() {
						userCodeSig.Set(code)
						verifyURISig.Set(targetURL)
					})
				},
				OnProgress: func(st string) {
					msg := st
					postUI(func() { stageMsg.Set(msg) })
				},
			})
			if err != nil {
				postUI(func() {
					if err != context.Canceled {
						errMsg.Set(err.Error())
					}
					busy.Set(false)
					cancelDevice = nil
				})
				return
			}
			if as := store.AuthStore(); as != nil {
				if serr := as.SaveOAuth(spec.ID, tokRes, spec.DefaultBaseURL, spec.Dialect, spec.DefaultModel); serr != nil {
					msg := serr.Error()
					postUI(func() {
						errMsg.Set(msg)
						busy.Set(false)
						cancelDevice = nil
					})
					return
				}
				as.SetStatus(spec.ID, auth.StatusValid, "device_code")
			}
			postUI(func() {
				cancelDevice = nil
				finishLogin(spec.DefaultModel)
			})
		}()
	}

	probeLocal := func() {
		busy.Set(true)
		errMsg.Set("")
		stageMsg.Set("正在探测本机模型…")
		postUI := makePostUI()
		go func() {
			kind := spec.ID
			entries, err := auth.ProbeLocalModels(context.Background(), spec.DefaultBaseURL, kind)
			if err != nil {
				msg := err.Error()
				postUI(func() {
					errMsg.Set(msg)
					busy.Set(false)
				})
				return
			}
			postUI(func() {
				store.ProbedModels.Set(mergeCatalogEntries(store.ProbedModels.Peek(), entries))
				stageMsg.Set(fmt.Sprintf("已发现 %d 个本地模型", len(entries)))
				busy.Set(false)
			})
		}()
	}

	saveCustom := func() {
		urlVal := strings.TrimSpace(customURL.Peek())
		modelVal := strings.TrimSpace(customModel.Peek())
		dialectVal := asternous.ModelDialect(customDialect.Peek())
		keyVal := strings.TrimSpace(keyDraft.Peek())
		if urlVal == "" || modelVal == "" {
			errMsg.Set("请填写 Base URL 和模型标识")
			return
		}
		if as := store.AuthStore(); as != nil {
			if err := as.SaveCustom("custom", urlVal, dialectVal, modelVal, keyVal, modelVal); err != nil {
				errMsg.Set(err.Error())
				return
			}
		} else if keyVal != "" {
			store.SetAPIKey(keyVal)
		}
		st := store.Settings.Peek()
		st.BaseURL = urlVal
		st.Dialect = dialectVal
		st.ModelID = modelVal
		store.Settings.Set(st)
		keyDraft.Set("")
		finishLogin(modelVal)
	}

	primaryLabel := "连接"
	var onPrimary func()
	switch spec.AuthKind {
	case auth.AuthOAuthPKCE:
		primaryLabel = "打开浏览器登录"
		onPrimary = startPKCE
	case auth.AuthDeviceCode:
		primaryLabel = "打开验证页"
		onPrimary = func() {
			if u := verifyURISig.Peek(); u != "" {
				_ = auth.OpenBrowser(u)
			} else {
				startDevice()
			}
		}
	case auth.AuthLocal:
		primaryLabel = "探测本机模型"
		onPrimary = probeLocal
	case auth.AuthCustom:
		primaryLabel = "保存并连接"
		onPrimary = saveCustom
	default:
		primaryLabel = "连接"
		onPrimary = saveAndVerifyAPIKey
	}

	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:        spec.Name,
		Mobile:       store.MobilePreview,
		OnClose:      store.CloseOverlay,
		BackLabel:    "返回",
		OnBack:       onBack,
		PrimaryLabel: primaryLabel,
		OnPrimary:    onPrimary,
		Body: func(isMobile bool) {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8)),
				s.Gap(float32(tok.Spacing12)),
			).Children(func() {
				if spec.LoginRiskWarning != "" {
					ui.Text(spec.LoginRiskWarning).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextMuted),
					)
				}

				switch spec.AuthKind {
				case auth.AuthOAuthPKCE:
					ui.Text("点击下方按钮在浏览器完成授权；若处于远程或 VPN 环境，可手动粘贴回调链接、授权码或 Setup Token。").Style(
						s.FontSize(float32(tok.TextData)),
						s.TextColor(tok.TextMuted),
					)
					ui.Show(func() bool { return authURLSig.Get() != "" }, func() {
						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Gap(float32(tok.Spacing8)),
							s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
							s.Radius(float32(tok.ControlRadius)),
							s.Background(tok.CodeBg),
						).Children(func() {
							components.IconBoxSized(lucide.ExternalLink(), tok.IconSm, tok.TextMuted)
							ui.Text(authURLSig).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextMuted),
								s.SingleLine(true),
								s.Ellipsis("…"),
								s.Grow(1),
								s.MinWidth(0),
							)
						})
					})
					components.HairlineDivider()
					ui.Text("手动粘贴回调链接 / 授权码 / code#state / Setup Token").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.TextMuted),
					)
					ui.Row().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing8))).Children(func() {
						components.TextBox(manualInput, components.TextBoxOptions{
							Placeholder: "http://127.0.0.1:.../callback?code=... 或 code#state",
						}).Style(s.Grow(1), s.MinWidth(0))
						components.ButtonWith("提交", components.ButtonOptions{
							Variant: components.ButtonSecondary,
						}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(submitManualPKCE)
					})

				case auth.AuthDeviceCode:
					ui.Text("使用设备配对码完成授权：点击「打开验证页」并在浏览器输入下方配对码。").Style(
						s.FontSize(float32(tok.TextData)),
						s.TextColor(tok.TextMuted),
					)
					ui.Show(func() bool { return userCodeSig.Get() != "" }, func() {
						ui.ButtonBase().
							Label("复制设备配对码").
							Style(
								motion.TactilePress(),
								s.Width(s.Fill),
								s.MinHeight(float32(tok.Spacing48+tok.Spacing24)),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Gap(float32(tok.Spacing8)),
								s.Radius(float32(tok.PanelRadius)),
								s.Background(tok.Fill2),
								s.BorderWidth(1),
								s.BorderColor(tok.Line1),
								s.Cursor(s.CursorPointer),
							).
							Children(func() {
								ui.Text(userCodeSig).Style(
									s.FontSize(float32(tok.TextPage)),
									s.FontWeight(s.Semibold),
									s.FontFeatures("tnum"),
									s.TextColor(tok.Text),
								)
								ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4))).Children(func() {
									components.IconBoxSized(lucide.Copy(), tok.IconSm, tok.TextMuted)
									ui.Text("点击复制").Style(
										s.FontSize(float32(tok.TextMeta)),
										s.TextColor(tok.TextMuted),
									)
								})
							}).
							OnClick(func() {
								stageMsg.Set("配对码：" + userCodeSig.Peek())
							})
					}, func() {
						components.ButtonWith("获取配对码", components.ButtonOptions{
							Variant: components.ButtonSecondary,
						}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(startDevice)
					})

				case auth.AuthLocal:
					ui.Text("本地运行免密离线可用；点击探测自动发现已下载模型。").Style(
						s.FontSize(float32(tok.TextData)),
						s.TextColor(tok.TextMuted),
					)
					ui.Dynamic(func() {
						probed := store.ProbedModels.Get()
						var found int
						for _, m := range probed {
							if m.ProviderID != spec.ID && !strings.EqualFold(m.Provider, spec.Name) {
								continue
							}
							found++
							mod := m
							renderSheetRow(tok, SheetRowOptions{
								Key:       "local-model:" + mod.ID,
								Icon:      lucide.Laptop(),
								Title:     mod.Label,
								Badge:     "local",
								BadgeTone: "neutral",
								Mobile:    isMobile,
								OnClick: func() {
									finishLogin(mod.ID)
									store.CloseOverlay()
								},
							})
						}
						if found == 0 {
							ui.Text("点击右下角「探测本机模型」扫描 " + spec.DefaultBaseURL).Style(
								s.FontSize(float32(tok.TextMeta)),
								s.TextColor(tok.TextPlaceholder),
							)
						}
					})

				case auth.AuthCustom:
					labeledField(tok, "Base URL", func() {
						components.TextBox(customURL, components.TextBoxOptions{Placeholder: "https://api.example.com/v1"}).Style(s.Grow(1))
					})
					labeledField(tok, "接口协议", func() {
						components.Select(customDialect, []components.SelectOption[string]{
							{Value: string(asternous.DialectOpenAI), Label: "OpenAI"},
							{Value: string(asternous.DialectOpenAIResponses), Label: "OpenAI Responses"},
							{Value: string(asternous.DialectAnthropic), Label: "Anthropic"},
							{Value: string(asternous.DialectGemini), Label: "Gemini"},
						}, "接口协议")
					})
					labeledField(tok, "模型标识", func() {
						components.TextBox(customModel, components.TextBoxOptions{Placeholder: "model-name"}).Style(s.Grow(1))
					})
					labeledField(tok, "API 密钥（可选）", func() {
						components.TextBox(keyDraft, components.TextBoxOptions{Placeholder: "sk-...", Password: true}).Style(s.Grow(1))
					})

				default: // AuthAPIKey
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(tok.Spacing8)),
					).Children(func() {
						ui.Text("密钥仅使用 AES-256-GCM 加密保存在本地，绝不写入日志或配置明文。").Style(
							s.FontSize(float32(tok.TextData)),
							s.TextColor(tok.TextMuted),
							s.Grow(1),
							s.MinWidth(0),
						)
						if strings.TrimSpace(spec.ConsoleURL) != "" {
							components.ButtonWith("获取密钥", components.ButtonOptions{
								Variant: components.ButtonGhost,
							}).Style(
								s.Radius(float32(tok.ControlRadius)),
								s.NoShrink(true),
							).OnClick(func() {
								_ = auth.OpenBrowser(spec.ConsoleURL)
							})
						}
					})
					inp := ui.TextInput(keyDraft).
						Placeholder("粘贴 " + spec.Name + " API 密钥").
						Password(true).
						OnSubmit(saveAndVerifyAPIKey)
					inp.Label(spec.Name + " API 密钥")
					inp.Style(
						s.Width(s.Fill),
						s.MinHeight(float32(tok.InputHeight)),
						s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(tok.RecessedWell),
						s.BorderWidth(1),
						s.BorderColor(tok.Line2),
						s.FontSize(float32(tok.TextBody)),
						s.TextColor(tok.Text),
						s.PlaceholderColor(tok.TextPlaceholder),
					)
				}

				// Stage checkmarks & error feedback.
				ui.Show(func() bool { return stageMsg.Get() != "" }, func() {
					ui.Row().Style(
						s.Align(s.Center),
						s.Gap(float32(tok.Spacing8)),
					).Children(func() {
						ui.Show(done, func() {
							components.IconBoxSized(lucide.Check(), tok.IconSm, tok.SuccessText)
						}, func() {
							components.IconBoxSized(lucide.RefreshCw(), tok.IconSm, tok.TextMuted)
						})
						ui.Text(stageMsg).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.Dynamic(func() s.Attr {
								if done.Get() {
									return s.TextColor(tok.SuccessText)
								}
								return s.TextColor(tok.TextMuted)
							}),
						)
					})
				})

				ui.Show(func() bool { return errMsg.Get() != "" }, func() {
					ui.Box().Style(
						s.Width(s.Fill),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
						s.Radius(float32(tok.ControlRadius)),
						s.Background(tok.DangerBg),
					).Children(func() {
						ui.Text(errMsg).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.DangerText),
						)
					})
				})
			})
		},
	})
}

func renderLogoutOverlay(tok tokens.Tokens, store *ChatStore) {
	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:   "退出已连接服务",
		Mobile:  store.MobilePreview,
		OnClose: store.CloseOverlay,
		Body: func(isMobile bool) {
			ui.Dynamic(func() {
				_ = store.AuthVersion.Get()
				as := store.AuthStore()
				var rows []auth.ProviderSpec
				for _, spec := range auth.Catalog() {
					if spec.AuthKind == auth.AuthLocal {
						continue
					}
					if store.IsProviderAuthenticated(spec.ID) {
						rows = append(rows, spec)
					}
				}
				if len(rows) == 0 {
					ui.Text("当前没有已登录或已保存密钥的云端服务商").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.TextPlaceholder),
						s.Padding(float32(tok.Spacing12)),
					)
					return
				}
				renderOverlayGroupHeader(tok, "已连接服务", len(rows))
				for _, sp := range rows {
					spec := sp
					badge, tone := originBadgeLabelAndTone(store.ProviderOriginOf(spec.ID))
					renderSheetRow(tok, SheetRowOptions{
						Key:       "logout:" + spec.ID,
						Icon:      lucide.LogOut(),
						Title:     spec.Name,
						Subtitle:  "点击断开并清除本地凭据",
						Badge:     badge,
						BadgeTone: tone,
						Mobile:    isMobile,
						OnClick: func() {
							if as != nil {
								_ = as.Delete(spec.ID)
							}
							if store.APIKey() != "" {
								store.ClearAPIKey()
							}
							store.BumpAuthVersion()
							store.GlobalStatus.Set("已断开 " + spec.Name)
						},
					})
				}
			})
		},
	})
}

func renderUsageOverlay(tok tokens.Tokens, store *ChatStore) {
	renderOverlaySheet(tok, OverlaySheetOptions{
		Title:        "用量与上下文",
		Mobile:       store.MobilePreview,
		OnClose:      store.CloseOverlay,
		PrimaryLabel: "压缩上下文",
		OnPrimary: func() {
			store.CloseOverlay()
			ExecuteSlashCommand(store, ChatCallbacks{}, "/compact")
		},
		Body: func(_ bool) {
			ui.Dynamic(func() {
				u := store.Usage.Get()
				cw := store.ContextWindow()
				toks := store.EstimateSessionTokens()
				pct := float64(store.ContextFraction()) * 100
				tr := store.Trace.Get()

				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(float32(tok.Spacing8)),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					usageStatRow(tok, "上下文窗口", fmt.Sprintf("%s / %s（%.1f%%）", formatTokenCount(toks), formatTokenCount(cw), pct))
					components.HairlineDivider()
					usageStatRow(tok, "Prompt 缓存命中率", fmt.Sprintf("%.1f%%", u.CacheHitRatio()*100))
					components.HairlineDivider()
					usageStatRow(tok, "工具调用", fmt.Sprintf("%d 次（异常 %d）", u.ToolSteps, tr.ToolErrors))
					components.HairlineDivider()
					usageStatRow(tok, "总轮次", fmt.Sprintf("%d 轮", tr.TotalTurns))
					if u.EstimatedCostUSD > 0 {
						components.HairlineDivider()
						usageStatRow(tok, "估算费用", fmt.Sprintf("~$%.4f", u.EstimatedCostUSD))
					}
				})
			})
		},
	})
}

func usageStatRow(tok tokens.Tokens, label, val string) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Padding(float32(tok.Spacing4), 0),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(float32(tok.TextData)),
			s.TextColor(tok.TextMuted),
		)
		ui.Text(val).Style(
			s.FontSize(float32(tok.TextData)),
			s.FontWeight(s.Medium),
			s.FontFeatures("tnum"),
			s.TextColor(tok.Text),
		)
	})
}

func formatTokenCount(n int) string {
	switch {
	case n >= 1000000:
		return fmt.Sprintf("%.1fM", float64(n)/1000000.0)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000.0)
	default:
		return itoa(n)
	}
}

func authKindIcon(k auth.AuthKind) *ui.SVG {
	switch k {
	case auth.AuthOAuthPKCE, auth.AuthDeviceCode:
		return lucide.LogIn()
	case auth.AuthLocal:
		return lucide.Laptop()
	case auth.AuthCustom:
		return lucide.Wrench()
	default:
		return lucide.Key()
	}
}

func shortAuthKindLabel(k auth.AuthKind) string {
	switch k {
	case auth.AuthOAuthPKCE:
		return "OAuth 登录"
	case auth.AuthDeviceCode:
		return "设备码"
	case auth.AuthLocal:
		return "本地免密"
	case auth.AuthCustom:
		return "自定义端点"
	default:
		return "API 密钥"
	}
}

func dedupStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func mergeCatalogEntries(base, extra []model.CatalogEntry) []model.CatalogEntry {
	seen := make(map[string]bool, len(base))
	out := make([]model.CatalogEntry, 0, len(base)+len(extra))
	for _, m := range base {
		k := strings.ToLower(m.ProviderID + ":" + m.ID)
		if !seen[k] {
			seen[k] = true
			out = append(out, m)
		}
	}
	for _, m := range extra {
		k := strings.ToLower(m.ProviderID + ":" + m.ID)
		if !seen[k] {
			seen[k] = true
			out = append(out, m)
		}
	}
	return out
}

var _ = time.Second
