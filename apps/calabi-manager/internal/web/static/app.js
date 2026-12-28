(() => {
  const SVG_NS = "http://www.w3.org/2000/svg";

  const I18N = {
    zh: {
      langSwitch: "EN",
      themeSystem: "跟随系统",
      themeLight: "浅色",
      themeDark: "深色",
      meshnet: (id) => `自建组网 #${id}`,
      loading: "正在连接 Calabi Manager…",
      refresh: "刷新",
      logout: "退出登录",
      setupTitle: "尚未初始化管理员密码",
      setupDesc: "为了安全，Calabi Manager 不会预置默认密码。请先在服务器本机执行以下命令设置管理员密码：",
      setupLocalHint: "如果直接运行二进制，也可执行：",
      recheckInit: "已设置，重新检查",
      loginTitle: "登录 Calabi Manager",
      loginDesc: "管理当前自建服务器的组网设备、路由、端点与邀请。",
      username: "用户名",
      password: "密码",
      signIn: "登录",
      signingIn: "登录中…",

      // Navigation & Breadcrumb
      navMesh: "组网管理",
      navEndpoints: "端点管理",
      navDevices: "设备列表",
      navInvites: "邀请",
      navAccount: "账号与安全",
      personalSection: "个人",
      umAppearance: "外观",
      umLanguage: "语言",
      umAdminRole: (u) => `${u} · 管理员`,
      mtabRoutes: (n) => n > 0 ? `子网 (${n})` : "子网",
      mtabServices: (n) => n > 0 ? `服务 (${n})` : "服务",
      mtabSettings: "设置",
      // Network overview (same wording as web/console meshOverview.*)
      mtabOverview: "网络概览",
      moStatOnline: "在线设备",
      moStatSeats: "组网席位",
      moStatSubnets: "子网",
      moStatServices: "服务",
      moStatExits: "出口设备",
      moAttention: "需要注意",
      moDeadSubnetTitle: "子网暂时无法访问",
      moDeadSubnetVia: "的路由设备离线：",
      moBadServiceTitle: "服务在组网地址上不通",
      moBadLoopback: "：应用只监听了本机地址",
      moBadDown: "：应用没有响应",
      moWhatsHere: "网络里有什么",
      moOnlineOnly: "只看在线",
      moSearch: "搜索设备、IP、标签、网段或服务",
      moMatched: (n) => `找到 ${n} 台`,
      moOffering: (n) => `提供子网或服务（${n}）`,
      moOthers: (n) => `其他设备（${n}）`,
      moAllDevices: (n) => `设备（${n}）`,
      moShowAll: (n) => `显示全部 ${n} 台`,
      moOfflineNote: "离线：这台设备上的子网和服务暂时无法访问",
      moNoDevices: "还没有设备加入组网",
      moNoActive: "还没有可用的已入网设备",
      moNoMatch: "没有符合条件的设备",
      moSubnets: "子网",
      moServices: "服务",
      moAlias: "替身网段",
      moExit: "出口设备",
      moReachOk: "可达",
      moReachLoopback: "组网不可达",
      moReachDown: "没有响应",
      moTypeDesktop: "桌面客户端",
      moTypeMobile: "手机客户端",
      moTypeCli: "普通客户端",
      moTypeUnknown: "未上报",
      eptabList: "端点列表",
      eptabSettings: "端点设置",
      eptabNames: "地址归属",
      epSubtitleNames: "查看每个外部地址（域名或端口）属于哪台设备，并决定有争议的地址归谁。",
      nmEnforceTitle: "地址归属保护",
      nmEnforceStarting: (by) => `正在生效：与协调器保持连接的边缘节点已经按新规则执行，包括已经在线的设备；联系不上的节点最迟 ${by} 起不再新开未确认归属的地址。`,
      nmEnforceOn: "已生效：设备只能使用属于自己的外部地址，离线设备的地址不会被其他设备占用。",
      nmEnforceOff: "未开启：任何已批准的设备都可以使用当前没人用的外部地址。下表是开启后的初始归属，可以先处理有冲突的地址。",
      nmEnforceBtn: "开启保护",
      nmStopBtn: "关闭保护",
      nmConfirmAllBtn: "全部确认",
      nmTableTitle: "外部地址",
      nmTableSubtitle: (contested, pending, on) => `需要处理的冲突 ${contested} 个，待确认 ${pending} 个。${on ? "待确认的地址原设备可以继续使用，其他设备不能占用。" : ""}`,
      nmEmpty: "还没有记录任何外部地址。",
      nmUnsupported: "当前协调器不支持地址归属（需要升级协调器，并使用数据库保存数据）。",
      thNmAddress: "外部地址",
      thNmState: "状态",
      thNmDevice: "设备",
      thNmSince: "记录时间",
      thNmAction: "操作",
      nmStatePending: "待确认",
      nmStateConfirmed: "已确认",
      nmStateContested: "有冲突",
      nmStateReserved: "已保留",
      nmAuto: (at) => `自动分配，闲置到 ${at} 后释放`,
      nmDeviceGone: (dev) => `${dev}（已删除）`,
      nmNobody: "无",
      nmConfirm: "确认",
      nmReserve: "保留",
      nmRelease: "释放",
      nmAssignTo: "指派给…",
      nmAskEnforceTitle: "开启地址归属保护",
      nmAskEnforceBody: (contested, reserved) => `开启后，设备只能使用属于自己的外部地址。现有端点继续可用${reserved > 0 ? `，但「已保留」的 ${reserved} 个地址任何设备都不能使用` : ""}。${contested > 0 ? `有 ${contested} 个地址被多台设备上报过：正在使用的保持不变，在您决定归属前不能新开。` : ""}`,
      nmAskStopTitle: "关闭地址归属保护",
      nmAskStopBody: "关闭后，任何已批准的设备都可以使用当前没人用的外部地址，包括离线设备的地址。已有的归属记录会保留。",
      nmAskAssignTitle: "指派外部地址",
      nmAskAssignBody: (name, dev) => `「${name}」将只属于设备「${dev}」。其他设备如果正在使用，会立即下线这个端点。`,
      nmAskReserveTitle: "保留外部地址",
      nmAskReserveBody: (name) => `任何设备都不能使用「${name}」，正在使用的端点会立即下线。`,
      nmAskReleaseTitle: "释放外部地址",
      nmAskReleaseBody: (name) => `将清除「${name}」的归属，下一个申请的设备会得到它。要交给指定设备，请用「指派给…」。`,
      nmDone: (name) => `已更新「${name}」的归属`,
      nmEnforcedToast: "地址归属保护正在生效",
      nmStoppedToast: "已关闭地址归属保护",
      nmConfirmedToast: "已确认所有待确认的地址",
      errNameChanged: "这个地址的归属刚刚变了，列表已刷新，请重新操作。",
      errNoEdgeAsks: "没有边缘节点在向协调器核对设备，现在开启会让新端点都无法使用。请先在协调器设置 CALABI_COORD_EDGE_TOKEN_FILE，并在每个边缘节点设置 CALABI_EDGE_REGISTRY_TOKEN_FILE。",
      deleteReleaseLabel: "同时释放它的外部地址",
      deleteReleaseDesc: "不勾选时，域名和端口仍归它，用同一把密钥重新加入后可以取回；开启「地址归属保护」后，其他设备不能占用。",
      revokeKeyAction: "吊销密钥",
      confirmRevokeKeyTitle: "吊销密钥并删除设备",
      confirmRevokeKeyBody: (dev) => `用于设备「${dev}」遗失或不再可信的情况：设备会被删除，它的密钥永远不能再加入，此操作无法撤销。它的外部地址会列入「地址归属」，等您决定归谁。如果设备上还留有可重复使用的邀请，请到「邀请」页一并吊销，否则对方可以作为新设备加入。`,
      toastKeyRevoked: (dev) => `已删除设备「${dev}」并吊销它的密钥`,
      meshTitle: "组网管理",
      meshSubtitle: "管理自建组网内的子网与出口路由、服务声明与审批策略（自建组网默认全互通）。",
      meshDevicesShortcut: "查看设备",
      devicesPageTitle: "设备列表",
      devicesPageSubtitle: "管理已登记到当前自建服务器的设备、审批状态、出口授权与软件版本（支持仅发布端点不启用组网）。",
      meshInviteShortcut: "+ 创建邀请",

      // Persistent right rail
      railHeaderTitle: "运行概览",
      railStatusRunning: "运行中",
      kpiDevicesLabel: "设备",
      kpiDevicesOnline: (n) => `${n} 在线`,
      kpiDevicesPending: (n) => `${n} 待审批`,
      kpiDevicesDisabled: (n) => `${n} 已停用`,
      kpiDevicesOffline: (n) => `${n} 离线`,
      kpiEndpointsLabel: "端点",
      railEpMonthTraffic: (v) => `本月 ${v}`,
      kpiEndpointsOnline: (n) => `${n} 在线`,
      kpiEndpointsPending: (n) => `${n} 待就绪`,
      kpiEndpointsOffline: (n) => `${n} 离线`,
      kpiEndpointsNoEdge: "未配置 Edge 节点",
      kpiEndpointsPaused: "已全局暂停端点授权",
      ovAttnTitle: "需要关注",
      ovAttnAllClear: "当前没有待审批事项，服务运行正常。",
      ovAttnPendingDevices: (n) => `${n} 台新设备等待入网审批`,
      ovAttnPendingSubnets: (n) => `${n} 条子网路由等待审批`,
      ovAttnPendingExits: (n) => `${n} 条出口路由等待审批`,
      ovAttnPendingAliases: (n) => `${n} 条主机替身地址申请`,
      ovAttnPendingServices: (n) => `${n} 个设备服务等待确认`,
      ovAttnNoEdge: "未配置 Edge 接入地址（设备暂无法发布端点）",
      ovAttnEpDisabled: "端点全局发布开关已关闭",
      ovServerTitle: "服务器状态",
      srvPublicAddr: "协调器公网地址",
      srvEdgeAddr: "Edge 接入地址",
      srvEpSwitch: "端点全局开关",
      srvEpOn: "允许发布",
      srvEpOff: "已暂停",
      srvDevicePolicy: "设备入网审批",
      srvSubnetPolicy: "子网路由审批",
      srvPolicyManual: "需管理员审批",
      srvPolicyAuto: "自动批准",
      srvAliasPool: "替身地址池",
      srvInvites: "可用邀请密钥",
      srvNotSet: "未配置",

      // Endpoints page (List + Settings)
      epTitle: "端点管理",
      epSubtitleList: "查看已入网设备通过自建 Edge 发布并上报的反向隧道（HTTP / HTTPS / TCP / UDP / SNI）。",
      epSubtitleSettings: "控制全网及各设备的端点发布授权与单设备上报上限。",
      epGuideBtn: "如何发布端点",
      epDisabledBanner: "当前已关闭「允许设备发布端点」总开关：新设备或重连设备将无法获取 Edge 授权，既有端点随即停止（边缘节点未与协调器核对设备时，最长 10 分钟）。",
      epNoEdgeBanner: "当前协调器未配置 Edge 接入地址（CALABI_COORD_EDGE_ADDR），设备可正常加入组网，但暂无法发布公网端点。",
      epFilterAll: "全部状态",
      epFilterOnline: "在线",
      epFilterOffline: "离线",
      epTypeAll: "全部协议",
      epDeviceAll: "全部设备",
      epSearchPlaceholder: "按端点名称、公网地址、本地目标或设备搜索",
      epPurgeOfflineBtn: (n) => n > 0 ? `清理离线残留 (${n})` : "清理离线残留",
      epTableTitle: "端点列表",
      epTableSubtitle: "端点由各设备自主配置并通过心跳上报；可查看详情、清理离线残留记录，或在「端点设置」中停用设备端点权限。",
      epSummaryPill: (on, total) => `${on} 在线 / 共 ${total} 个`,
      thEpName: "端点名称",
      thEpPublic: "公网地址",
      thEpLocal: "本地目标",
      thEpDevice: "所属设备",
      thEpTraffic: "近 30 天流量",
      thEpStatus: "状态",
      thEpReported: "最近上报",
      epStatusOnline: "在线",
      epStatusPending: "待就绪",
      epStatusOffline: "离线",
      epDeviceBlockedBadge: "已禁端点",
      epEmpty: "暂无符合条件的端点。",
      epEmptyUnsupported: "当前协调器未启用端点列表查询（或尚未升级到支持该接口的版本）。",
      epCopyBtn: "复制",
      epDetailBtn: "详情",
      epCleanBtn: "清理",
      epDetailTitle: (name) => `端点详情：${name}`,
      epDetailSubtitle: "由设备心跳上报的实时端点与流量信息。",
      epDetailClose: "关闭",
      epDetailFirstSeen: "首次上报",
      epDetailLastReported: "最近上报",
      epDetailDevicePerm: "设备端点权限",
      epDetailGoDevice: "在设备中查看",
      epDetailDisableDev: "禁止该设备发布端点",
      epDetailEnableDev: "恢复该设备发布端点",
      confirmDeleteEpTitle: "确认清理端点记录",
      confirmDeleteEpBody: (name, dev) => `将从管理后台移除设备「${dev}」上报的端点记录「${name}」。若设备仍在运行该隧道，下次心跳会重新上报；若设备已停用该隧道，记录将被永久清除。`,
      confirmPurgeOfflineTitle: "确认批量清理离线残留端点",
      confirmPurgeOfflineBody: (n) => `将清除当前 ${n} 条非在线（或所属设备已离线）的端点记录，不会影响在线端点与历史流量统计。`,
      epGlobalSettingsTitle: "全局端点策略",
      epGlobalSettingsSubtitle: "控制整个自建服务器的 Edge 凭证签发与上报限制，保存后持久化在协调器数据库中。",
      epSettingEnabledTitle: "允许设备发布端点（Edge 授权总开关）",
      epSettingEnabledDesc: "关闭后，协调器将拒绝为任何设备签发或续期 Edge 端点凭证（不影响组网内设备互通）。",
      epSettingMaxLabel: "单设备最大上报端点数（0 表示不限，最大 256）",
      epSettingMaxDesc: "限制单台设备单次向协调器上报并展示的端点数量。",
      epSettingsSaveBtn: "保存端点设置",
      epDevPermTitle: "按设备端点权限",
      epDevPermSubtitle: "可单独禁止或恢复某台设备的端点发布权限，不影响该设备的组网连接。",
      epDevPermEmpty: "暂无已入网设备。",
      thEpDevName: "设备",
      thEpDevCount: "已上报端点数",
      thEpDevPerm: "端点权限",
      epPermAllowed: "允许发布",
      epPermBlocked: "已禁止",
      epPermDisableBtn: "禁止发布",
      epPermEnableBtn: "允许发布",
      edgeTrustPinned: "证书固定",
      edgeTrustSystem: "系统 CA",
      epGuideTitle: "如何向本服务器发布端点",
      epGuideDesc: "自建模式下，所有已入网且已批准的设备均可直接向服务器配置的 Edge 节点发布反向隧道，无需在后台预先创建。",
      epGuideStep1Title: "1. 当前服务器的 Edge 接入地址",
      epGuideStep1Desc: "设备入网后会自动从协调器获取下方 Edge 地址与证书指纹，无需手动配置：",
      epGuideNoEdgeCode: "# 尚未配置 CALABI_COORD_EDGE_ADDR\n# 请在服务端 docker-compose.yml / 环境变量中配置后重启 coord",
      epGuideStep2Title: "2. 在已入网设备上启动端点",
      epGuideStep2Desc: "通过命令行、桌面端本地控制台（http://127.0.0.1:7400）或 OpenWrt LuCI（服务 → Calabi）发布即可：",
      epGuideStep3Title: "3. 权限控制与回收",
      epGuideStep3Desc: "可在「端点 → 端点设置」中全局暂停或按单台设备禁止端点发布，也可在「设备」页停用或删除设备；既有端点随即停止（边缘节点未与协调器核对设备时，最长 10 分钟）。",
      epGuideClose: "知道了",
      toastEpSettingsSaved: "端点设置已保存",
      toastEpDevPermUpdated: (dev) => `已更新设备「${dev}」的端点权限`,
      toastEpDeleted: (name) => `已清理端点记录「${name}」`,
      toastEpPurged: (n) => n > 0 ? `已清理 ${n} 条离线残留端点记录` : "没有可清理的离线端点",

      // Mesh / Devices / Subnets / Services / Invites / Settings / Account copy
      meshPendingExitBanner: (n) => `${n} 台设备正在申请作为出口节点`,
      meshShowPendingExits: "仅看待审批出口",
      meshPendingExitFilter: "当前仅显示有待审批出口路由的设备",
      meshDeviceFilterBanner: (dev) => `当前仅查看设备：${dev}`,
      meshShowAll: "显示全部",
      meshPendingSvcBanner: (n) => `${n} 个设备声明的服务等待确认（点击标签快速确认）`,
      meshPendingSvcMore: (n) => `等还有 ${n} 个`,
      meshClickConfirm: "点击确认该服务",
      devFilterAll: "全部",
      devFilterOnline: "在线",
      devFilterPending: "待审批",
      devFilterDisabled: "已停用",
      thDevName: "名称",
      thDevMesh: "组网信息",
      thDevOverlay: "Overlay 地址",
      thDevTags: "标签",
      thDevDerp: "中继归属",
      thDevSeen: "最后心跳",
      thDevJoined: "注册时间",
      thDevTunnels: "端点数",
      thDevOs: "系统",
      thDevAppVer: "应用版本",
      thDevCoreVer: "核心版本",
      devDetailTitle: "详情",
      devDetailHostName: "主机名",
      devDetailResources: "子网与服务",
      unknownValue: "未知",
      exitBadge: "出口",
      exitReviewAction: "审核出口",
      exitManageAction: "管理出口",
      exitModalTitle: (dev) => `出口节点授权：${dev}`,
      exitApprovedDesc: "该设备已获准作为出口节点，组网内其他设备可选择经由它访问互联网。",
      exitPendingDesc: "该设备声明了默认出口路由（0.0.0.0/0 或 ::/0），批准后其他设备即可将其设为出口节点。",
      exitScopeHint: "批准或撤销会同时作用于该设备声明的 IPv4 与 IPv6 默认出口路由。",
      exitRevokeTitle: (dev) => `确认撤销 ${dev} 的出口授权`,
      exitRevokeDesc: "撤销后，其他正在使用该设备作为出口节点的流量将立即停止经由它转发。",
      toastExitApproved: (dev) => `已批准设备「${dev}」的出口授权`,
      toastExitRevoked: (dev) => `已撤销设备「${dev}」的出口授权`,
      devSubnetsLink: (n) => `子网 (${n})`,
      devServicesLink: (n) => `服务 (${n})`,
      tagAddPromptTitle: "添加设备标签",
      tagAddPromptBody: (dev) => `为设备「${dev}」添加一个标签名称（例如 router、office，会自动补全 tag: 前缀）。`,
      tagAddPromptLabel: "标签名称",
      derpDefaultTag: "默认节点",
      derpSelfTag: "自建节点",
      timeJustNow: "刚刚",
      timeSecAgo: (n) => `${n} 秒前`,
      timeMinAgo: (n) => `${n} 分钟前`,
      timeHourAgo: (n) => `${n} 小时前`,
      timeDayAgo: (n) => `${n} 天前`,

      subnetAliasUsage: (u, b, r) => `替身地址池：已用 ${u} / 上限 ${b}（剩余 ${r} 个地址）`,
      subnetDeviceFiltered: (dev) => `当前仅查看设备「${dev}」声明的子网`,
      subnetClearFilter: "清除筛选",
      thSubnetRouter: "出口设备",
      thSubnetAliases: "主机替身",
      thSubnetApproval: "审批状态",
      subnetHostAliasCount: (n) => `${n} 个主机替身`,
      subnetManageAliases: "管理主机替身",
      subnetAliasModalTitle: (cidr) => `主机替身管理：${cidr}`,
      subnetAliasOverlap: "检测到该子网与其他已批准子网存在网段重叠，建议为需访问的主机分配独立替身地址以避免冲突。",
      subnetAliasNeedSubnet: "所属子网尚未批准，请先批准该子网路由后再审批其下的主机替身申请。",
      subnetAliasHowTo: "当多个局域网网段冲突时，设备可为单台内网主机申请固定替身 IP（/32）；批准后自动从替身地址池分配。",
      subnetAliasLegacy: "当前子网级替身前缀：",
      subnetAliasEmpty: "该子网下暂无主机替身地址申请。",
      thShTarget: "目标主机",
      thShAlias: "替身 IP",
      subnetAliasPending: "待审批",
      subnetAliasUnassigned: "待分配",
      confirmRevokeHostAliasTitle: "确认撤销主机替身地址",
      confirmRevokeHostAliasBody: (host) => `撤销主机 ${host} 的替身地址后，经由该替身 IP 的访问将立即中断。`,

      svcListIntro: "汇总组网内各设备声明或管理员录入的服务清单；设备声明的服务需管理员确认后生效。",
      svcSearchPlaceholder: "按服务名、设备、组网地址或本地目标搜索",
      svcDeviceAll: "全部设备",
      svcStatusAll: "全部状态",
      svcStatusPending: "待确认",
      svcStatusConfirmed: "已确认",
      svcStatusConsole: "管理员添加",
      svcOpenModalBtn: "+ 添加服务",
      thSvcAddr: "组网访问地址",
      thSvcTarget: "本地目标",
      thSvcReach: "可达性",
      thSvcNote: "备注",
      svcDeviceDisabled: "设备已停用",
      svcDevicePending: "设备待审批",
      svcSourceConsole: "管理员",
      svcParkAction: "暂停",
      svcReachOk: "正常",
      svcReachOkTip: "设备已探测确认：目标地址与组网地址均正常响应。",
      svcReachLoopback: "仅本机可达",
      svcReachLoopbackTip: "目标服务仅监听本机回环地址，其他组网设备无法直连，请将服务监听改为 0.0.0.0 或组网 IP。",
      svcReachRemoteTip: (tgt) => `设备可访问 ${tgt}，但组网侧探测未通，请检查防火墙或监听地址。`,
      svcReachDown: "不可达",
      svcReachDownTip: "设备无法连接到本地目标端口，请确认对应服务已启动。",
      svcReachUnknownTip: "暂无探测结果（设备离线、UDP 服务或尚未上报）。",
      svcNameHint: "仅小写字母、数字和连字符，组网内可通过 svc:<名称> 识别。",
      svcTargetHint: "仅允许回环地址（如 127.0.0.1:5432），留空默认 127.0.0.1:<端口>。",
      svcTargetLoopbackErr: "目标地址仅支持本机回环地址（127.x.x.x / localhost / ::1）",
      svcNoteLabel: "备注（可选）",
      svcNotePlaceholder: "例如：生产 PostgreSQL 只读库",
      svcNoMatch: "暂无符合条件的服务。",

      renameAction: "重命名",
      tagsAction: "标签",
      deleteAction: "删除",
      promptSave: "保存",
      renameDeviceTitle: "重命名设备",
      renameDeviceBody: (dev) => `为设备「${dev}」设置新的组网名称（仅字母、数字和连字符，组网内唯一）。`,
      renameDeviceLabel: "新设备名称",
      editTagsTitle: "编辑设备标签",
      editTagsBody: (dev) => `用逗号分隔多个标签（例如 tag:router, tag:office），留空则清空标签。`,
      editTagsLabel: "设备标签",
      confirmDeleteDeviceTitle: "确认永久删除设备",
      confirmDeleteDeviceBody: (dev) => `删除设备「${dev}」会释放其组网地址并清除关联的服务，它的端点随即停止。它需要邀请才能重新加入。`,
      svcCreateTitle: "管理员添加服务",
      svcCreateSubtitle: "由管理员直接录入的服务自动处于「已确认」状态，设备无法覆盖或篡改。",
      svcNodeLabel: "所属设备",
      svcNameLabel: "服务名称",
      svcProtoLabel: "协议",
      svcPortLabel: "端口",
      svcTargetLabel: "目标地址（可选）",
      svcCreateBtn: "添加服务",
      confirmDeleteServiceTitle: "确认删除服务",
      confirmDeleteServiceBody: (dev, svc) => `确定要删除设备「${dev}」上的管理员服务「${svc}」吗？`,
      settingAliasBudgetLabel: "替身地址池预算（总地址数，0 表示默认）",
      settingAliasBudgetDesc: (u, b) => `当前已用 ${u} 个地址（生效上限 ${b}）。`,
      accountSecurityTitle: "账号与安全",
      accountSecuritySubtitle: "修改 Calabi Manager 管理员密码会立即使其他浏览器会话失效；也可单独注销其他设备的登录态。",
      sessionsTitle: (n) => `当前活跃会话：${n} 个`,
      sessionsDesc: "包含当前浏览器窗口及其他尚未过期的管理员登录。",
      revokeOtherSessionsBtn: "注销其他会话",
      pwCurrentLabel: "当前密码",
      pwNewLabel: "新密码（至少 10 位）",
      pwSaveBtn: "更新密码",
      toastAliasUpdated: (dev, host) => `已更新 ${dev} 的替身地址 ${host}`,
      toastDeviceDeleted: (dev) => `已删除设备「${dev}」`,
      toastServiceCreated: (svc) => `已添加服务「${svc}」`,
      toastServiceDeleted: (svc) => `已删除服务「${svc}」`,
      toastPasswordChanged: "管理员密码已更新，其他会话已失效",
      toastSessionsRevoked: (n) => n > 0 ? `已注销 ${n} 个其他会话` : "没有其他活跃会话",
      filterAll: "全部",
      filterPending: "待审批",
      filterApproved: "已批准",
      searchPlaceholder: "按设备名、主机名、IP 或 CIDR 搜索",
      deviceSearchPlaceholder: "按设备名、主机名、Overlay IP 或标签搜索",
      subnetsTitle: "子网路由",
      subnetsSubtitle: "设备声明的局域网 CIDR。批准后同组网设备将收到对应路由，撤销后立即停止分发。",
      exitsTitle: "出口设备路由",
      exitsSubtitle: "默认路由（0.0.0.0/0、::/0）单列管理。批准后该设备可作为出口设备转发其他设备的互联网流量。",
      devicesTitle: "设备管理",
      devicesSubtitle: "审批新加入的设备，或停用/恢复已有设备。停用会立即结束该设备的组网会话并撤回其提供的路由与端点授权。",
      servicesTitle: "设备服务列表",
      servicesSubtitle: "管理设备声明或管理员录入的组网内部服务清单，便于成员发现与访问。",
      invitesPageTitle: "邀请",
      invitesPageSubtitle: "生成一次性或可复用的自建服务器入网邀请密钥、链接与移动端二维码。",
      inviteCreateTitle: "创建邀请",
      inviteCreateSubtitle: "生成后仅显示一次完整密钥，可为新入网设备预设标签。",
      invitesListTitle: "邀请列表",
      invitesListSubtitle: "撤销邀请会阻止新设备继续使用该密钥入网，不会断开已入网设备。",
      settingsTitle: "组网审批策略",
      settingsSubtitle: "持久化保存在协调器数据库中。自建组网默认全互通；此处仅控制新设备与新路由的审批策略。",
      thDevice: "设备",
      thCidr: "CIDR",
      thStatus: "状态",
      thAction: "操作",
      thDevRoutes: "已批准路由",
      thSvcName: "服务",
      thSvcEndpoint: "端口与目标",
      thInvKey: "密钥前缀与备注",
      thInvUses: "使用次数",
      thInvExpires: "过期时间",
      statusPending: "待审批",
      statusApproved: "已批准",
      statusConfirmed: "已确认",
      statusUnconfirmed: "待确认",
      online: "在线",
      offline: "离线",
      endpointRecentlyReported: "近期有端点上报",
      deviceAppVersion: "应用版本",
      deviceCoreVersion: "核心版本",
      deviceVersionUnknown: "版本未知",
      disabled: "已停用",
      devicePending: "待审批",
      deviceActive: "已批准",
      aliasPrefix: (a) => `别名：${a}`,
      approve: "批准",
      revoke: "撤销",
      confirmAction: "确认",
      unconfirmAction: "取消确认",
      disableAction: "停用设备",
      enableAction: "恢复设备",
      meshDisableAction: "停用组网",
      meshEnableAction: "恢复组网",
      meshDisabled: "组网已停用",
      deleteDeviceAction: "删除设备",
      unapproveDevice: "撤销批准",
      working: "处理中…",
      subnetsEmpty: "暂无符合条件的子网路由声明。",
      exitsEmpty: "暂无符合条件的出口设备路由声明。",
      devicesEmpty: "暂无符合条件的设备。",
      servicesEmpty: "暂无设备声明的服务。",
      invitesEmpty: "暂无邀请记录。",
      invitesUnsupported: "当前协调器未启用自建邀请密钥存储。",
      policyManual: "当前组网的持久化审批策略：新声明的子网路由与出口路由需要管理员手动批准（协调器需以 CALABI_COORD_SELFHOST_ROUTE_POLICY=managed 启动才会执行）。",
      policyAutoSubnets: "当前组网已开启普通子网自动批准，新声明的出口路由仍需管理员手动批准。",
      inviteNoteLabel: "备注（可选）",
      inviteUsesLabel: "允许设备数",
      inviteExpiryLabel: "有效期",
      inviteTagsLabel: "设备标签（逗号分隔，可选）",
      inviteCreateBtn: "生成邀请",
      inviteSecretTitle: "新邀请已生成（仅本次显示完整密钥）",
      inviteSecretHint: "请立即复制发送或扫码加入，关闭或刷新页面后无法再次查看完整密钥。",
      inviteQrCaption: "移动端扫码加入",
      inviteQrAlt: "邀请链接二维码",
      copyUrl: "复制链接",
      copyCmd: "复制命令",
      copyKey: "复制密钥",
      copied: "已复制到剪贴板",
      copyManualHint: "已选中内容，请按 Ctrl+C / Cmd+C 复制",
      invStateUsable: "可用",
      invStateUsedUp: "已用尽",
      invStateExpired: "已过期",
      invStateRevoked: "已撤销",
      neverExpires: "永不过期",
      usesUnlimited: (u) => `${u} / 不限`,
      usesLimited: (u, m) => `${u} / ${m}`,
      settingRequireDeviceTitle: "新设备入网需要管理员审批",
      settingRequireDeviceDesc: "开启后，新加入的设备在管理员批准前无法与组网内其他设备互通；已入网设备自动保留。",
      settingAutoSubnetsTitle: "自动批准普通子网路由",
      settingAutoSubnetsDesc: "开启后，未冲突的普通子网声明将自动生效；出口路由（0.0.0.0/0、::/0）始终需要管理员手动审批。",
      settingsManagedNote: "说明：自建组网内设备默认全互通（ACL 访问控制与连接审计为平台版专属能力）。路由审批策略在协调器配置 CALABI_COORD_SELFHOST_ROUTE_POLICY=managed 时生效。",
      settingsSaveBtn: "保存策略",
      confirmCancel: "取消",
      confirmRevokeSubnetTitle: "确认撤销子网路由",
      confirmRevokeSubnetBody: (dev, cidr) => `撤销后，其他设备将立即失去经由设备「${dev}」访问 ${cidr} 的路由。`,
      confirmApproveExitTitle: "确认批准出口设备路由",
      confirmApproveExitBody: (dev, cidr) => `批准后，设备「${dev}」可向同组网设备提供默认出口路由（${cidr}）。`,
      confirmRevokeExitTitle: "确认撤销出口设备路由",
      confirmRevokeExitBody: (dev, cidr) => `撤销后，其他设备将不能再经由设备「${dev}」使用默认出口路由（${cidr}）。`,
      confirmDisableDeviceTitle: "确认停用设备",
      confirmDisableDeviceBody: (dev) => `停用设备「${dev}」会结束其组网会话并停止签发新的 Edge 凭证。已签发的凭证在到期前仍可能有效。`,
      confirmDisableMeshTitle: "确认停用组网",
      confirmDisableMeshBody: (dev) => `停用「${dev}」的组网会使其组网路由和组网服务不可达。设备保留，已有端点继续运行，恢复组网后沿用原有组网配置。`,
      confirmUnapproveDeviceTitle: "确认撤销设备批准",
      confirmUnapproveDeviceBody: (dev) => `撤销设备「${dev}」的入网批准后，它将从所有对端 NetMap 中移除，下列已批准路由与服务也会随之中断：`,
      confirmUnconfirmServiceTitle: "确认取消服务确认",
      confirmUnconfirmServiceBody: (dev, svc) => `确定要将设备「${dev}」上的服务「${svc}」标记为待确认吗？`,
      confirmRevokeInviteTitle: "确认撤销邀请",
      confirmRevokeInviteBody: (prefix) => `撤销邀请 ${prefix}… 后，新设备将无法再使用它入网。已入网的设备不受影响。`,
      impactDevice: (dev, ip) => `受影响设备：${dev}${ip ? ` (${ip})` : ""}`,
      impactRoute: (r) => `受影响路由：${r}`,
      impactService: (s) => `受影响服务：${s}`,
      toastApproved: (dev, cidr) => `已批准 ${dev} 的路由 ${cidr}`,
      toastRevoked: (dev, cidr) => `已撤销 ${dev} 的路由 ${cidr}`,
      toastDeviceUpdated: (dev) => `已更新设备「${dev}」状态`,
      toastServiceUpdated: (svc) => `已更新服务「${svc}」确认状态`,
      toastInviteRevoked: (id) => `已撤销邀请 #${id}`,
      toastSettingsSaved: "审批策略已保存",
      errRouteWithdrawn: "该设备已撤回此路由声明，已自动刷新最新列表。",
      errCoordAuth: "协调器管理接口鉴权失败，请检查服务端管理令牌配置。",
      errCoordUnavailable: "无法连接协调器管理接口，请确认协调器正在运行。",
      errUnauthorized: "登录状态已失效，请重新登录。",
      errGeneric: "操作失败，请稍后重试。"
    },
    en: {
      langSwitch: "中文",
      themeSystem: "System",
      themeLight: "Light",
      themeDark: "Dark",
      meshnet: (id) => `Self-hosted #${id}`,
      loading: "Connecting to Calabi Manager…",
      refresh: "Refresh",
      logout: "Sign out",
      setupTitle: "Administrator Password Not Set",
      setupDesc: "Calabi Manager does not ship with a default password. Initialize the administrator account on the server host first:",
      setupLocalHint: "If running the binary directly on the host:",
      recheckInit: "Recheck",
      loginTitle: "Sign in to Calabi Manager",
      loginDesc: "Manage mesh devices, routes, endpoints, and invites for this self-hosted server.",
      username: "Username",
      password: "Password",
      signIn: "Sign in",
      signingIn: "Signing in…",

      navMesh: "Mesh",
      navEndpoints: "Endpoints",
      navDevices: "Devices",
      navInvites: "Invites",
      navAccount: "Account & Security",
      personalSection: "Personal",
      umAppearance: "Appearance",
      umLanguage: "Language",
      umAdminRole: (u) => `${u} · Admin`,
      mtabRoutes: (n) => n > 0 ? `Subnets (${n})` : "Subnets",
      mtabServices: (n) => n > 0 ? `Services (${n})` : "Services",
      mtabSettings: "Settings",
      // Network overview (same wording as web/console meshOverview.*)
      mtabOverview: "Network overview",
      moStatOnline: "Online devices",
      moStatSeats: "Mesh seats",
      moStatSubnets: "Subnets",
      moStatServices: "Services",
      moStatExits: "Exit devices",
      moAttention: "Needs attention",
      moDeadSubnetTitle: "Subnet unreachable for now",
      moDeadSubnetVia: "router offline: ",
      moBadServiceTitle: "Service unreachable on the mesh",
      moBadLoopback: ": the app only listens on localhost",
      moBadDown: ": the app isn’t responding",
      moWhatsHere: "What’s on the network",
      moOnlineOnly: "Online only",
      moSearch: "Search devices, IPs, tags, subnets or services",
      moMatched: (n) => `${n} found`,
      moOffering: (n) => `With subnets or services (${n})`,
      moOthers: (n) => `Other devices (${n})`,
      moAllDevices: (n) => `Devices (${n})`,
      moShowAll: (n) => `Show all ${n}`,
      moOfflineNote: "Offline: subnets and services on this device are unreachable for now",
      moNoDevices: "No devices have joined the mesh yet",
      moNoActive: "No usable devices in the mesh yet",
      moNoMatch: "No matching devices",
      moSubnets: "Subnets",
      moServices: "Services",
      moAlias: "Stand-in range",
      moExit: "Exit device",
      moReachOk: "reachable",
      moReachLoopback: "mesh-unreachable",
      moReachDown: "not answering",
      moTypeDesktop: "Desktop",
      moTypeMobile: "Mobile",
      moTypeCli: "Standard client",
      moTypeUnknown: "Not reported",
      eptabList: "List",
      eptabSettings: "Settings",
      eptabNames: "Addresses",
      epSubtitleNames: "See which device each external address (domain or port) belongs to, and decide the ones in question.",
      nmEnforceTitle: "Address protection",
      nmEnforceStarting: (by) => `Taking effect: edges connected to the coordinator already enforce it, also for devices that are online. Any other edge opens no unconfirmed address after ${by}.`,
      nmEnforceOn: "In effect: a device can only use external addresses that are its own. No other device can take the address of one that is offline.",
      nmEnforceOff: "Off: any approved device can use any external address that is free right now. The table shows what protection would start from; you can settle conflicts first.",
      nmEnforceBtn: "Turn on",
      nmStopBtn: "Turn off",
      nmConfirmAllBtn: "Confirm all",
      nmTableTitle: "External addresses",
      nmTableSubtitle: (contested, pending, on) => `${contested} in conflict, ${pending} to confirm.${on ? " The device of an address you have not confirmed can go on using it; others cannot take it." : ""}`,
      nmEmpty: "No external addresses recorded yet.",
      nmUnsupported: "This coordinator does not support address protection (it needs an update, and a database).",
      thNmAddress: "External address",
      thNmState: "State",
      thNmDevice: "Device",
      thNmSince: "Recorded",
      thNmAction: "Actions",
      nmStatePending: "To confirm",
      nmStateConfirmed: "Confirmed",
      nmStateContested: "Conflict",
      nmStateReserved: "Reserved",
      nmAuto: (at) => `Assigned automatically; freed if unused until ${at}`,
      nmDeviceGone: (dev) => `${dev} (deleted)`,
      nmNobody: "None",
      nmConfirm: "Confirm",
      nmReserve: "Reserve",
      nmRelease: "Release",
      nmAssignTo: "Assign to…",
      nmAskEnforceTitle: "Turn on address protection",
      nmAskEnforceBody: (contested, reserved) => `Devices will only be able to use external addresses that are their own. Endpoints in use stay up${reserved > 0 ? `, except on the ${reserved} reserved address(es), which nobody may use` : ""}.${contested > 0 ? ` ${contested} address(es) were reported by several devices: whoever is using one keeps it, and nobody can open it anew until you decide.` : ""}`,
      nmAskStopTitle: "Turn off address protection",
      nmAskStopBody: "Any approved device will be able to use any external address that is free, including that of a device that is offline. What is recorded is kept.",
      nmAskAssignTitle: "Assign external address",
      nmAskAssignBody: (name, dev) => `"${name}" will belong to "${dev}" alone. If another device is using it, that endpoint goes down at once.`,
      nmAskReserveTitle: "Reserve external address",
      nmAskReserveBody: (name) => `No device will be able to use "${name}". An endpoint using it goes down at once.`,
      nmAskReleaseTitle: "Release external address",
      nmAskReleaseBody: (name) => `"${name}" will belong to nobody, and the next device to ask gets it. To give it to a device, use "Assign to…".`,
      nmDone: (name) => `Updated "${name}"`,
      nmEnforcedToast: "Address protection is taking effect",
      nmStoppedToast: "Address protection is off",
      nmConfirmedToast: "Confirmed all addresses",
      errNameChanged: "This address has just changed. The list is refreshed; please try again.",
      errNoEdgeAsks: "No edge is asking the coordinator about devices, so every new endpoint would be refused. First set CALABI_COORD_EDGE_TOKEN_FILE on the coordinator and CALABI_EDGE_REGISTRY_TOKEN_FILE on every edge.",
      deleteReleaseLabel: "Also release its external addresses",
      deleteReleaseDesc: "Otherwise its domains and ports stay its own, and it gets them back when it joins again with the same key. While address protection is on, no other device can take them.",
      revokeKeyAction: "Revoke key",
      confirmRevokeKeyTitle: "Revoke key and delete device",
      confirmRevokeKeyBody: (dev) => `For when "${dev}" is lost or no longer trusted: the device is deleted and its key can never join again. This cannot be undone. Its external addresses wait under Addresses for you to decide. If a reusable invite may still be on the device, revoke it under Invites as well, or it can join as a new device.`,
      toastKeyRevoked: (dev) => `Deleted "${dev}" and revoked its key`,
      meshTitle: "Mesh",
      meshSubtitle: "Manage subnet and exit routes, declared services, and approval policies (full-mesh allow-all).",
      meshDevicesShortcut: "View devices",
      devicesPageTitle: "Devices",
      devicesPageSubtitle: "Manage devices enrolled on this self-hosted server, approval status, exit authorization, and software versions.",
      meshInviteShortcut: "+ Create invite",

      railHeaderTitle: "Live Status",
      railStatusRunning: "Running",
      kpiDevicesLabel: "Devices",
      kpiDevicesOnline: (n) => `${n} online`,
      kpiDevicesPending: (n) => `${n} pending`,
      kpiDevicesDisabled: (n) => `${n} disabled`,
      kpiDevicesOffline: (n) => `${n} offline`,
      kpiEndpointsLabel: "Endpoints",
      railEpMonthTraffic: (v) => `${v} / mo`,
      kpiEndpointsOnline: (n) => `${n} online`,
      kpiEndpointsPending: (n) => `${n} pending`,
      kpiEndpointsOffline: (n) => `${n} offline`,
      kpiEndpointsNoEdge: "No edge configured",
      kpiEndpointsPaused: "Endpoint publishing paused",
      ovAttnTitle: "Needs Attention",
      ovAttnAllClear: "No pending approvals. Everything looks healthy.",
      ovAttnPendingDevices: (n) => `${n} device(s) awaiting approval`,
      ovAttnPendingSubnets: (n) => `${n} subnet route(s) awaiting approval`,
      ovAttnPendingExits: (n) => `${n} exit route(s) awaiting approval`,
      ovAttnPendingAliases: (n) => `${n} host alias request(s)`,
      ovAttnPendingServices: (n) => `${n} declared service(s) unconfirmed`,
      ovAttnNoEdge: "No Edge address configured (devices cannot publish endpoints)",
      ovAttnEpDisabled: "Global endpoint publishing switch is off",
      ovServerTitle: "Server Status",
      srvPublicAddr: "Coordinator address",
      srvEdgeAddr: "Edge address",
      srvEpSwitch: "Endpoint publishing",
      srvEpOn: "Allowed",
      srvEpOff: "Paused",
      srvDevicePolicy: "Device enrollment",
      srvSubnetPolicy: "Subnet routes",
      srvPolicyManual: "Approval required",
      srvPolicyAuto: "Auto-approve",
      srvAliasPool: "Alias pool",
      srvInvites: "Usable invites",
      srvNotSet: "Not set",

      epTitle: "Endpoints",
      epSubtitleList: "Reverse tunnels (HTTP / HTTPS / TCP / UDP / SNI) published by enrolled devices through your self-hosted Edge.",
      epSubtitleSettings: "Control global and per-device endpoint publishing permissions and per-device limits.",
      epGuideBtn: "How to publish",
      epDisabledBanner: "Global endpoint publishing is currently paused. New and reconnecting devices will not receive Edge grants; existing endpoints stop at once, or within 10 minutes on an edge that does not check devices with the coordinator.",
      epNoEdgeBanner: "No Edge address is configured on this coordinator (CALABI_COORD_EDGE_ADDR). Devices can join the mesh, but cannot publish public endpoints yet.",
      epFilterAll: "All",
      epFilterOnline: "Online",
      epFilterOffline: "Offline",
      epTypeAll: "All types",
      epDeviceAll: "All devices",
      epSearchPlaceholder: "Filter by name, public address, local target, or device",
      epPurgeOfflineBtn: (n) => n > 0 ? `Purge offline (${n})` : "Purge offline",
      epTableTitle: "Reported Endpoints",
      epTableSubtitle: "Endpoints are configured on each device and reported via heartbeat. Inspect details, clean up stale offline records, or manage device permissions in Settings.",
      epSummaryPill: (on, total) => `${on} online / ${total} total`,
      thEpName: "Endpoint",
      thEpPublic: "Public address",
      thEpLocal: "Local target",
      thEpDevice: "Device",
      thEpTraffic: "30d traffic",
      thEpStatus: "Status",
      thEpReported: "Last reported",
      epStatusOnline: "Online",
      epStatusPending: "Pending",
      epStatusOffline: "Offline",
      epDeviceBlockedBadge: "Blocked",
      epEmpty: "No matching endpoints.",
      epEmptyUnsupported: "This coordinator does not expose the endpoint list API yet.",
      epCopyBtn: "Copy",
      epDetailBtn: "Details",
      epCleanBtn: "Clean up",
      epDetailTitle: (name) => `Endpoint: ${name}`,
      epDetailSubtitle: "Live endpoint metadata and traffic reported by the device.",
      epDetailClose: "Close",
      epDetailFirstSeen: "First seen",
      epDetailLastReported: "Last reported",
      epDetailDevicePerm: "Device endpoint permission",
      epDetailGoDevice: "View in Devices",
      epDetailDisableDev: "Block device endpoints",
      epDetailEnableDev: "Allow device endpoints",
      confirmDeleteEpTitle: "Clean up endpoint record",
      confirmDeleteEpBody: (name, dev) => `Remove reported endpoint "${name}" on "${dev}" from Manager? If the device is still running this tunnel, it will reappear on the next heartbeat.`,
      confirmPurgeOfflineTitle: "Purge offline endpoint records",
      confirmPurgeOfflineBody: (n) => `Remove ${n} offline or stale endpoint record(s)? Online endpoints and historical traffic totals are unaffected.`,
      epGlobalSettingsTitle: "Global Endpoint Policy",
      epGlobalSettingsSubtitle: "Controls Edge grant issuance and report caps across this self-hosted server.",
      epSettingEnabledTitle: "Allow devices to publish endpoints (global switch)",
      epSettingEnabledDesc: "When off, the coordinator stops issuing or renewing Edge grants for all devices (mesh connectivity is unaffected).",
      epSettingMaxLabel: "Max reported endpoints per device (0 = unlimited, max 256)",
      epSettingMaxDesc: "Caps how many endpoints each device may report to the coordinator.",
      epSettingsSaveBtn: "Save endpoint settings",
      epDevPermTitle: "Per-Device Endpoint Permissions",
      epDevPermSubtitle: "Allow or block endpoint publishing for individual devices without disconnecting them from the mesh.",
      epDevPermEmpty: "No enrolled devices yet.",
      thEpDevName: "Device",
      thEpDevCount: "Reported endpoints",
      thEpDevPerm: "Permission",
      epPermAllowed: "Allowed",
      epPermBlocked: "Blocked",
      epPermDisableBtn: "Block",
      epPermEnableBtn: "Allow",
      edgeTrustPinned: "Pinned cert",
      edgeTrustSystem: "System CA",
      epGuideTitle: "Publish an Endpoint to This Server",
      epGuideDesc: "In self-hosted mode, any approved enrolled device can serve reverse tunnels through your configured Edge without pre-creating them here.",
      epGuideStep1Title: "1. Configured Edge address",
      epGuideStep1Desc: "Enrolled devices automatically learn this Edge address and certificate pin from the coordinator:",
      epGuideNoEdgeCode: "# CALABI_COORD_EDGE_ADDR is not set\n# Configure it in docker-compose.yml / env and restart coord",
      epGuideStep2Title: "2. Start a tunnel on any enrolled device",
      epGuideStep2Desc: "Use the CLI, desktop local console (http://127.0.0.1:7400), or OpenWrt LuCI (Services → Calabi):",
      epGuideStep3Title: "3. Access & revocation",
      epGuideStep3Desc: "Toggle global or per-device permissions under Endpoints → Settings, or disable/delete the device under Devices; existing endpoints stop at once, or within 10 minutes on an edge that does not check devices with the coordinator.",
      epGuideClose: "Got it",
      toastEpSettingsSaved: "Endpoint settings saved",
      toastEpDevPermUpdated: (dev) => `Updated endpoint permission for "${dev}"`,
      toastEpDeleted: (name) => `Cleaned up endpoint record "${name}"`,
      toastEpPurged: (n) => n > 0 ? `Cleaned up ${n} offline endpoint record(s)` : "No offline endpoints to clean up",

      meshPendingExitBanner: (n) => `${n} device(s) requesting exit node authorization`,
      meshShowPendingExits: "Show pending exits",
      meshPendingExitFilter: "Filtered to devices with pending exit routes",
      meshDeviceFilterBanner: (dev) => `Filtered to device: ${dev}`,
      meshShowAll: "Show all",
      meshPendingSvcBanner: (n) => `${n} declared service(s) awaiting confirmation (click a tag to confirm)`,
      meshPendingSvcMore: (n) => `+${n} more`,
      meshClickConfirm: "Click to confirm service",
      devFilterAll: "All",
      devFilterOnline: "Online",
      devFilterPending: "Pending",
      devFilterDisabled: "Disabled",
      thDevName: "Name",
      thDevMesh: "Mesh info",
      thDevOverlay: "Overlay IP",
      thDevTags: "Tags",
      thDevDerp: "Relay",
      thDevSeen: "Last seen",
      thDevJoined: "Registered",
      thDevTunnels: "Endpoints",
      thDevOs: "OS",
      thDevAppVer: "App version",
      thDevCoreVer: "Core version",
      devDetailTitle: "Details",
      devDetailHostName: "Host name",
      devDetailResources: "Subnets & services",
      unknownValue: "Unknown",
      exitBadge: "Exit",
      exitReviewAction: "Review exit",
      exitManageAction: "Manage exit",
      exitModalTitle: (dev) => `Exit authorization: ${dev}`,
      exitApprovedDesc: "This device is authorized as an exit node; peers can route internet traffic through it.",
      exitPendingDesc: "This device advertised default exit route(s) (0.0.0.0/0 or ::/0). Approving allows peers to use it as an exit node.",
      exitScopeHint: "Approving or revoking applies to both IPv4 and IPv6 default exit routes on this device.",
      exitRevokeTitle: (dev) => `Revoke exit authorization for ${dev}`,
      exitRevokeDesc: "Peers currently using this device as an exit node will stop routing internet traffic through it.",
      toastExitApproved: (dev) => `Approved exit authorization for "${dev}"`,
      toastExitRevoked: (dev) => `Revoked exit authorization for "${dev}"`,
      devSubnetsLink: (n) => `Subnets (${n})`,
      devServicesLink: (n) => `Services (${n})`,
      tagAddPromptTitle: "Add device tag",
      tagAddPromptBody: (dev) => `Add a tag label for "${dev}" (e.g. router, office — the "tag:" prefix is added automatically).`,
      tagAddPromptLabel: "Tag label",
      derpDefaultTag: "Default",
      derpSelfTag: "Self-hosted",
      timeJustNow: "just now",
      timeSecAgo: (n) => `${n}s ago`,
      timeMinAgo: (n) => `${n}m ago`,
      timeHourAgo: (n) => `${n}h ago`,
      timeDayAgo: (n) => `${n}d ago`,

      subnetAliasUsage: (u, b, r) => `Alias address pool: ${u} / ${b} used (${r} remaining)`,
      subnetDeviceFiltered: (dev) => `Showing subnets advertised by "${dev}"`,
      subnetClearFilter: "Clear filter",
      thSubnetRouter: "Router device",
      thSubnetAliases: "Host aliases",
      thSubnetApproval: "Approval",
      subnetHostAliasCount: (n) => `${n} host aliases`,
      subnetManageAliases: "Host aliases",
      subnetAliasModalTitle: (cidr) => `Host aliases: ${cidr}`,
      subnetAliasOverlap: "This subnet overlaps another approved subnet. Consider using host stand-in aliases to avoid routing conflicts.",
      subnetAliasNeedSubnet: "Approve the parent subnet route first before managing host alias requests under it.",
      subnetAliasHowTo: "Devices can request single-host stand-in IPs (/32) to avoid LAN CIDR collisions; approving assigns an IP from the alias pool.",
      subnetAliasLegacy: "Legacy subnet alias prefix:",
      subnetAliasEmpty: "No host alias requests under this subnet.",
      thShTarget: "Target host",
      thShAlias: "Stand-in IP",
      subnetAliasPending: "Pending",
      subnetAliasUnassigned: "Unassigned",
      confirmRevokeHostAliasTitle: "Revoke host stand-in address",
      confirmRevokeHostAliasBody: (host) => `Connections using the stand-in address for ${host} will stop working immediately.`,

      svcListIntro: "All services declared by devices or authored by an administrator across the meshnet. Device declarations require confirmation.",
      svcSearchPlaceholder: "Filter by service, device, overlay address, or target",
      svcDeviceAll: "All devices",
      svcStatusAll: "All statuses",
      svcStatusPending: "Pending",
      svcStatusConfirmed: "Confirmed",
      svcStatusConsole: "Admin-added",
      svcOpenModalBtn: "+ Add service",
      thSvcAddr: "Mesh address",
      thSvcTarget: "Local target",
      thSvcReach: "Reachability",
      thSvcNote: "Note",
      svcDeviceDisabled: "Device disabled",
      svcDevicePending: "Device pending",
      svcSourceConsole: "Admin",
      svcParkAction: "Pause",
      svcReachOk: "Reachable",
      svcReachOkTip: "Device confirmed both local target and mesh overlay port respond.",
      svcReachLoopback: "Loopback only",
      svcReachLoopbackTip: "Service is listening on loopback only; bind 0.0.0.0 or the overlay IP so peers can connect.",
      svcReachRemoteTip: (tgt) => `Device reached ${tgt}, but mesh overlay probe failed. Check bind address or firewall.`,
      svcReachDown: "Unreachable",
      svcReachDownTip: "Device could not reach the local target port. Verify the application is running.",
      svcReachUnknownTip: "Not yet probed (device offline, UDP service, or awaiting next report).",
      svcNameHint: "Lowercase letters, digits, and hyphens; referenced as svc:<name>.",
      svcTargetHint: "Loopback only (e.g. 127.0.0.1:5432); leave blank for 127.0.0.1:<port>.",
      svcTargetLoopbackErr: "Target must be a loopback address (127.x.x.x / localhost / ::1)",
      svcNoteLabel: "Note (optional)",
      svcNotePlaceholder: "e.g. Production PostgreSQL read replica",
      svcNoMatch: "No matching services.",

      renameAction: "Rename",
      tagsAction: "Tags",
      deleteAction: "Delete",
      promptSave: "Save",
      renameDeviceTitle: "Rename device",
      renameDeviceBody: (dev) => `Set a new MagicDNS name for "${dev}" (letters, digits, hyphens; unique in this meshnet).`,
      renameDeviceLabel: "New device name",
      editTagsTitle: "Edit device tags",
      editTagsBody: (dev) => `Comma-separated tags for "${dev}" (e.g. tag:router, tag:office). Leave blank to clear.`,
      editTagsLabel: "Device tags",
      confirmDeleteDeviceTitle: "Permanently delete device",
      confirmDeleteDeviceBody: (dev) => `Deleting "${dev}" releases its mesh addresses, removes its services and stops its endpoints. It needs an invite to join again.`,
      svcCreateTitle: "Add service (admin)",
      svcCreateSubtitle: "Services authored here are automatically confirmed and cannot be overwritten by the device.",
      svcNodeLabel: "Device",
      svcNameLabel: "Service name",
      svcProtoLabel: "Protocol",
      svcPortLabel: "Port",
      svcTargetLabel: "Target addr (optional)",
      svcCreateBtn: "Add service",
      confirmDeleteServiceTitle: "Delete service",
      confirmDeleteServiceBody: (dev, svc) => `Delete admin-authored service "${svc}" on "${dev}"?`,
      settingAliasBudgetLabel: "Alias address pool budget (0 = default)",
      settingAliasBudgetDesc: (u, b) => `Currently using ${u} addresses (effective budget ${b}).`,
      accountSecurityTitle: "Account & Security",
      accountSecuritySubtitle: "Changing your password invalidates every other session immediately, or revoke other sessions directly.",
      sessionsTitle: (n) => `Active sessions: ${n}`,
      sessionsDesc: "Includes this browser and any other unexpired administrator sign-ins.",
      revokeOtherSessionsBtn: "Sign out other sessions",
      pwCurrentLabel: "Current password",
      pwNewLabel: "New password (min 10 chars)",
      pwSaveBtn: "Update password",
      toastAliasUpdated: (dev, host) => `Updated host alias ${host} on ${dev}`,
      toastDeviceDeleted: (dev) => `Deleted device "${dev}"`,
      toastServiceCreated: (svc) => `Added service "${svc}"`,
      toastServiceDeleted: (svc) => `Deleted service "${svc}"`,
      toastPasswordChanged: "Password updated and other sessions revoked",
      toastSessionsRevoked: (n) => n > 0 ? `Revoked ${n} other session(s)` : "No other active sessions",
      filterAll: "All",
      filterPending: "Pending",
      filterApproved: "Approved",
      searchPlaceholder: "Filter by device, hostname, IP, or CIDR",
      deviceSearchPlaceholder: "Filter by device, hostname, overlay IP, or tag",
      subnetsTitle: "Subnet Routes",
      subnetsSubtitle: "LAN CIDRs advertised by devices. Peers receive the route once approved and lose it immediately when revoked.",
      exitsTitle: "Exit Device Routes",
      exitsSubtitle: "Default routes (0.0.0.0/0, ::/0) are listed separately. Approving lets peers route internet traffic through that device.",
      devicesTitle: "Devices",
      devicesSubtitle: "Approve new devices or disable/re-enable existing ones. Disabling ends the device's mesh session and removes its routes and edge grants.",
      servicesTitle: "Declared Services",
      servicesSubtitle: "Manage mesh-internal services declared by devices or authored by an administrator.",
      invitesPageTitle: "Invites",
      invitesPageSubtitle: "Mint single-use or reusable enrollment keys, join links, and mobile QR codes for this server.",
      inviteCreateTitle: "Create Invite",
      inviteCreateSubtitle: "The full key is displayed once upon creation; optional tags apply to devices enrolling with it.",
      invitesListTitle: "Invites",
      invitesListSubtitle: "Revoking an invite stops new devices from enrolling with it. Already enrolled devices stay connected.",
      settingsTitle: "Meshnet Approval Policy",
      settingsSubtitle: "Persisted in the coordinator database. Self-hosted meshnets are allow-all; these switches govern device and route approvals.",
      thDevice: "Device",
      thCidr: "CIDR",
      thStatus: "Status",
      thAction: "Action",
      thDevRoutes: "Approved routes",
      thSvcName: "Service",
      thSvcEndpoint: "Port & target",
      thInvKey: "Key prefix & note",
      thInvUses: "Uses",
      thInvExpires: "Expires",
      statusPending: "Pending",
      statusApproved: "Approved",
      statusConfirmed: "Confirmed",
      statusUnconfirmed: "Unconfirmed",
      online: "Online",
      offline: "Offline",
      endpointRecentlyReported: "Recent endpoint report",
      deviceAppVersion: "App version",
      deviceCoreVersion: "Core version",
      deviceVersionUnknown: "Version unknown",
      disabled: "Disabled",
      devicePending: "Pending",
      deviceActive: "Approved",
      aliasPrefix: (a) => `Alias: ${a}`,
      approve: "Approve",
      revoke: "Revoke",
      confirmAction: "Confirm",
      unconfirmAction: "Unconfirm",
      disableAction: "Disable device",
      enableAction: "Restore device",
      meshDisableAction: "Disable mesh",
      meshEnableAction: "Restore mesh",
      meshDisabled: "Mesh disabled",
      deleteDeviceAction: "Delete device",
      unapproveDevice: "Revoke approval",
      working: "Working…",
      subnetsEmpty: "No matching subnet route advertisements.",
      exitsEmpty: "No matching exit route advertisements.",
      devicesEmpty: "No matching devices.",
      servicesEmpty: "No declared services.",
      invitesEmpty: "No invites yet.",
      invitesUnsupported: "This coordinator does not mint self-hosted invite keys.",
      policyManual: "Persisted meshnet approval policy: newly advertised subnet and exit routes wait for administrator approval (requires coordinator CALABI_COORD_SELFHOST_ROUTE_POLICY=managed).",
      policyAutoSubnets: "Normal subnet auto-approval is enabled for this meshnet; newly advertised exit routes still require approval.",
      inviteNoteLabel: "Note (optional)",
      inviteUsesLabel: "Max devices",
      inviteExpiryLabel: "Expires in",
      inviteTagsLabel: "Device tags (comma-separated, optional)",
      inviteCreateBtn: "Create invite",
      inviteSecretTitle: "Invite created (shown once)",
      inviteSecretHint: "Copy, share, or scan the QR code now. The full secret key is never shown again after closing or refreshing.",
      inviteQrCaption: "Scan on mobile to join",
      inviteQrAlt: "Invite link QR code",
      copyUrl: "Copy link",
      copyCmd: "Copy command",
      copyKey: "Copy key",
      copied: "Copied to clipboard",
      copyManualHint: "Text selected. Press Ctrl+C / Cmd+C to copy.",
      invStateUsable: "Usable",
      invStateUsedUp: "Used up",
      invStateExpired: "Expired",
      invStateRevoked: "Revoked",
      neverExpires: "Never",
      usesUnlimited: (u) => `${u} / unlimited`,
      usesLimited: (u, m) => `${u} / ${m}`,
      settingRequireDeviceTitle: "Require administrator approval for new devices",
      settingRequireDeviceDesc: "When enabled, newly enrolled devices cannot reach peers until approved. Existing devices are grandfathered.",
      settingAutoSubnetsTitle: "Auto-approve non-conflicting subnet routes",
      settingAutoSubnetsDesc: "When enabled, normal subnet routes take effect automatically; exit routes (0.0.0.0/0, ::/0) still require manual approval.",
      settingsManagedNote: "Note: self-hosted meshnets are full-mesh allow-all (ACL policies and connection auditing are platform-only). Route approval policies take effect when coord runs with CALABI_COORD_SELFHOST_ROUTE_POLICY=managed.",
      settingsSaveBtn: "Save policy",
      confirmCancel: "Cancel",
      confirmRevokeSubnetTitle: "Revoke subnet route",
      confirmRevokeSubnetBody: (dev, cidr) => `Peers will immediately stop receiving the route to ${cidr} via "${dev}".`,
      confirmApproveExitTitle: "Approve exit route",
      confirmApproveExitBody: (dev, cidr) => `Device "${dev}" will be allowed to serve default exit route (${cidr}) for peers in this meshnet.`,
      confirmRevokeExitTitle: "Revoke exit route",
      confirmRevokeExitBody: (dev, cidr) => `Peers will no longer receive default exit route (${cidr}) from "${dev}".`,
      confirmDisableDeviceTitle: "Disable device",
      confirmDisableDeviceBody: (dev) => `Disabling "${dev}" ends its mesh session and stops new Edge grants. Existing grants may stay valid until they expire.`,
      confirmDisableMeshTitle: "Disable mesh",
      confirmDisableMeshBody: (dev) => `Disabling mesh for "${dev}" makes its mesh routes and mesh services unavailable. The device and its endpoints stay available. Restoring mesh reuses its mesh settings.`,
      confirmUnapproveDeviceTitle: "Revoke device approval",
      confirmUnapproveDeviceBody: (dev) => `Revoking approval for "${dev}" removes it from all peer netmaps and stops its approved routes and services:`,
      confirmUnconfirmServiceTitle: "Unconfirm service",
      confirmUnconfirmServiceBody: (dev, svc) => `Mark service "${svc}" on "${dev}" as unconfirmed?`,
      confirmRevokeInviteTitle: "Revoke invite",
      confirmRevokeInviteBody: (prefix) => `Revoking invite ${prefix}… prevents new devices from joining with it. Already enrolled devices stay connected.`,
      impactDevice: (dev, ip) => `Affected device: ${dev}${ip ? ` (${ip})` : ""}`,
      impactRoute: (r) => `Affected route: ${r}`,
      impactService: (s) => `Affected service: ${s}`,
      toastApproved: (dev, cidr) => `Approved ${cidr} on ${dev}`,
      toastRevoked: (dev, cidr) => `Revoked ${cidr} on ${dev}`,
      toastDeviceUpdated: (dev) => `Updated device "${dev}"`,
      toastServiceUpdated: (svc) => `Updated service "${svc}"`,
      toastInviteRevoked: (id) => `Revoked invite #${id}`,
      toastSettingsSaved: "Approval policy saved",
      errRouteWithdrawn: "The device withdrew this route advertisement. List refreshed.",
      errCoordAuth: "Coordinator admin API authentication failed. Check server token configuration.",
      errCoordUnavailable: "Cannot reach the coordinator admin API.",
      errUnauthorized: "Your session has expired. Please sign in again.",
      errGeneric: "Request failed. Please try again."
    }
  };

  const state = {
    lang: detectLang(),
    theme: detectTheme(),
    sideCollapsed: localStorage.getItem("calabi_manager_side_collapsed") === "1",
    csrfToken: "",
    username: "",
    meshnetID: 1,
    activePage: "devices",
    activeMeshTab: "overview",
    activeEpTab: "list",
    filter: "all",
    query: "",
    deviceQuery: "",
    meshDevStatusFilter: "all",
    meshDeviceFilter: 0,
    meshPendingExitsOnly: false,
    subnetDeviceFilter: 0,
    svcDeviceFilter: 0,
    svcStatusFilter: "all",
    svcQuery: "",
    activeExitNodeID: 0,
    activeDetailNodeID: 0,
    activeSubnetAliasKey: "",
    epStatusFilter: "all",
    epTypeFilter: "all",
    epDeviceFilter: "all",
    epQuery: "",
    data: null,
    tunnelsData: null,
    trafficData: null,
    pendingKeys: new Set(),
    confirmResolve: null,
    promptResolve: null
  };

  function detectLang() {
    const saved = localStorage.getItem("calabi_manager_lang");
    if (saved === "zh" || saved === "en") return saved;
    return (navigator.language || "").toLowerCase().startsWith("zh") ? "zh" : "en";
  }

  function detectTheme() {
    const saved = localStorage.getItem("calabi_manager_theme");
    if (saved === "light" || saved === "dark" || saved === "system") return saved;
    return "system";
  }

  function syncUserMenuChecks() {
    for (const mode of ["system", "light", "dark"]) {
      const btn = el("um-theme-" + mode);
      if (btn) {
        const on = state.theme === mode;
        btn.classList.toggle("is-on", on);
        btn.setAttribute("aria-checked", on ? "true" : "false");
      }
    }
    const labelKey = state.theme === "dark" ? "themeDark" : state.theme === "light" ? "themeLight" : "themeSystem";
    if (el("um-theme-current")) el("um-theme-current").textContent = t(labelKey);

    for (const code of ["zh", "en"]) {
      const btn = el("um-lang-" + code);
      if (btn) {
        const on = state.lang === code;
        btn.classList.toggle("is-on", on);
        btn.setAttribute("aria-checked", on ? "true" : "false");
      }
    }
    if (el("um-lang-current")) el("um-lang-current").textContent = state.lang === "zh" ? "简体中文" : "English";
    if (el("um-account")) el("um-account").classList.toggle("is-active", state.activePage === "account");
  }

  function applyTheme() {
    const prefersDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
    const eff = state.theme === "system" ? (prefersDark ? "dark" : "light") : state.theme;
    if (eff === "dark") document.documentElement.setAttribute("data-theme", "dark");
    else document.documentElement.removeAttribute("data-theme");
    const labelKey = state.theme === "dark" ? "themeDark" : state.theme === "light" ? "themeLight" : "themeSystem";
    if (el("auth-theme-toggle")) el("auth-theme-toggle").textContent = t(labelKey);
    syncUserMenuChecks();
  }

  function setThemeMode(mode) {
    if (mode !== "system" && mode !== "light" && mode !== "dark") return;
    state.theme = mode;
    localStorage.setItem("calabi_manager_theme", state.theme);
    applyTheme();
  }

  function cycleTheme() {
    const order = ["system", "light", "dark"];
    setThemeMode(order[(order.indexOf(state.theme) + 1) % order.length]);
  }

  function setLanguage(lang) {
    if (lang !== "zh" && lang !== "en") return;
    if (state.lang === lang) return;
    state.lang = lang;
    localStorage.setItem("calabi_manager_lang", state.lang);
    applyStaticCopy();
  }

  function closeUserMenu() {
    const pop = el("user-menu-popover");
    const trig = el("user-menu-trigger");
    if (pop) pop.classList.add("hidden");
    if (trig) {
      trig.classList.remove("is-open");
      trig.setAttribute("aria-expanded", "false");
    }
    for (const id of ["um-theme-wrap", "um-lang-wrap"]) {
      const w = el(id);
      if (w) w.classList.remove("is-open");
    }
    for (const id of ["um-theme-trigger", "um-lang-trigger"]) {
      const b = el(id);
      if (b) b.setAttribute("aria-expanded", "false");
    }
  }

  function toggleUserMenu() {
    const pop = el("user-menu-popover");
    const trig = el("user-menu-trigger");
    if (!pop || !trig) return;
    const willOpen = pop.classList.contains("hidden");
    if (!willOpen) { closeUserMenu(); return; }
    syncUserMenuChecks();
    pop.classList.remove("hidden");
    trig.classList.add("is-open");
    trig.setAttribute("aria-expanded", "true");
  }

  function t(key, ...args) {
    const val = I18N[state.lang][key];
    return typeof val === "function" ? val(...args) : val;
  }

  const el = (id) => document.getElementById(id);

  function svgEl(tag, attrs = {}) {
    const node = document.createElementNS(SVG_NS, tag);
    for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, String(v));
    return node;
  }

  function setView(name) {
    const authed = name === "dashboard";
    el("auth-shell").classList.toggle("hidden", authed);
    el("view-dashboard").classList.toggle("hidden", !authed);
    for (const v of ["loading", "setup", "login"]) {
      el("view-" + v).classList.toggle("hidden", authed || v !== name);
    }
  }

  function applySidebarState() {
    el("calabi-side").classList.toggle("is-collapsed", state.sideCollapsed);
  }

  function closeMobileSidebar() {
    el("calabi-side").classList.remove("is-mobile-open");
    el("side-backdrop").classList.remove("is-open");
  }

  function updateBreadcrumb() {
    el("crumb-scope").textContent = state.activePage === "account"
      ? t("personalSection")
      : t("meshnet", state.meshnetID);
    const pageNames = {
      mesh: t("navMesh"),
      endpoints: t("navEndpoints"),
      devices: t("navDevices"),
      invites: t("navInvites"),
      account: t("navAccount")
    };
    el("crumb-page").textContent = pageNames[state.activePage] || "";
    const subSep = el("crumb-sub-sep");
    const subEl = el("crumb-sub");
    if (state.activePage === "mesh") {
      const mNames = {
        overview: t("mtabOverview"),
        routes: t("mtabRoutes", 0),
        services: t("mtabServices", 0),
        settings: t("mtabSettings")
      };
      subEl.textContent = mNames[state.activeMeshTab] || "";
      subSep.classList.remove("hidden");
      subEl.classList.remove("hidden");
    } else if (state.activePage === "endpoints") {
      subEl.textContent = { names: t("eptabNames"), settings: t("eptabSettings") }[state.activeEpTab] || t("eptabList");
      subSep.classList.remove("hidden");
      subEl.classList.remove("hidden");
    } else {
      subSep.classList.add("hidden");
      subEl.classList.add("hidden");
    }
  }

  function setPage(page, subTab) {
    state.activePage = page;
    if (page === "mesh" && subTab) state.activeMeshTab = subTab;
    if (page === "endpoints" && subTab) state.activeEpTab = subTab;
    for (const p of ["mesh", "endpoints", "devices", "invites", "account"]) {
      el("page-" + p).classList.toggle("hidden", p !== page);
      const navBtn = el("nav-" + p);
      if (navBtn) navBtn.classList.toggle("active", p === page);
    }
    if (el("um-account")) el("um-account").classList.toggle("is-active", page === "account");
    if (page === "mesh") setMeshTab(state.activeMeshTab, false);
    if (page === "endpoints") setEpTab(state.activeEpTab, false);
    closeUserMenu();
    closeMobileSidebar();
    updateBreadcrumb();
    if (page === "endpoints" && !state.tunnelsData) loadTunnels();
  }

  function setMeshTab(tabName, updateCrumb = true) {
    state.activeMeshTab = tabName;
    for (const name of ["overview", "routes", "services", "settings"]) {
      el("mpane-" + name).classList.toggle("hidden", name !== tabName);
      el("mtab-" + name).classList.toggle("active", name === tabName);
    }
    if (updateCrumb) updateBreadcrumb();
  }

  function epSubtitle() {
    return { names: t("epSubtitleNames"), settings: t("epSubtitleSettings") }[state.activeEpTab] || t("epSubtitleList");
  }

  function setEpTab(tabName, updateCrumb = true) {
    state.activeEpTab = tabName;
    for (const name of ["list", "names", "settings"]) {
      el("eppane-" + name).classList.toggle("hidden", name !== tabName);
      el("eptab-" + name).classList.toggle("active", name === tabName);
    }
    el("ep-subtitle").textContent = epSubtitle();
    if (tabName === "names") loadEndpointNames();
    if (updateCrumb) updateBreadcrumb();
  }

  function applyStaticCopy() {
    document.documentElement.lang = state.lang === "zh" ? "zh-CN" : "en";
    applyTheme();
    el("auth-lang-toggle").textContent = t("langSwitch");
    el("meshnet-badge").textContent = t("meshnet", state.meshnetID);
    el("loading-text").textContent = t("loading");
    el("refresh-btn").textContent = t("refresh");
    el("setup-title").textContent = t("setupTitle");
    el("setup-desc").textContent = t("setupDesc");
    el("setup-local-hint").textContent = t("setupLocalHint");
    el("recheck-init-btn").textContent = t("recheckInit");
    el("login-title").textContent = t("loginTitle");
    el("login-desc").textContent = t("loginDesc");
    el("login-user-label").textContent = t("username");
    el("login-pass-label").textContent = t("password");
    el("login-submit").textContent = t("signIn");

    // Sidebar labels & user menu
    el("nav-label-mesh").textContent = t("navMesh");
    el("nav-label-endpoints").textContent = t("navEndpoints");
    el("nav-label-devices").textContent = t("navDevices");
    el("nav-label-invites").textContent = t("navInvites");
    el("um-account-label").textContent = t("navAccount");
    el("um-theme-label").textContent = t("umAppearance");
    el("um-theme-system-label").textContent = t("themeSystem");
    el("um-theme-light-label").textContent = t("themeLight");
    el("um-theme-dark-label").textContent = t("themeDark");
    el("um-lang-label").textContent = t("umLanguage");
    el("um-logout-label").textContent = t("logout");
    el("user-menu-caption").textContent = t("umAdminRole", state.username || "admin");
    syncUserMenuChecks();

    // Persistent right rail
    el("rail-header-title").textContent = t("railHeaderTitle");
    el("rail-status-pill").textContent = t("railStatusRunning");
    el("rail-devices-label").textContent = t("kpiDevicesLabel");
    el("rail-endpoints-label").textContent = t("kpiEndpointsLabel");
    el("rail-attn-title").textContent = t("ovAttnTitle");
    el("rail-server-title").textContent = t("ovServerTitle");

    // Endpoints
    el("ep-title").textContent = t("epTitle");
    el("ep-subtitle").textContent = epSubtitle();
    el("ep-guide-btn").textContent = t("epGuideBtn");
    el("eptab-list").textContent = t("eptabList");
    el("eptab-settings").textContent = t("eptabSettings");
    el("eptab-names").textContent = t("eptabNames");
    el("nm-enforce-title").textContent = t("nmEnforceTitle");
    el("nm-table-title").textContent = t("nmTableTitle");
    el("nm-confirm-all-btn").textContent = t("nmConfirmAllBtn");
    for (const [id, key] of [["address", "thNmAddress"], ["state", "thNmState"], ["device", "thNmDevice"], ["since", "thNmSince"], ["action", "thNmAction"]]) {
      el("th-nm-" + id).textContent = t(key);
    }
    el("ep-disabled-banner").textContent = t("epDisabledBanner");
    el("ep-no-edge-banner").textContent = t("epNoEdgeBanner");
    el("ep-filter-all").textContent = t("epFilterAll");
    el("ep-filter-online").textContent = t("epFilterOnline");
    el("ep-filter-offline").textContent = t("epFilterOffline");
    el("ep-type-all").textContent = t("epTypeAll");
    el("ep-search-input").placeholder = t("epSearchPlaceholder");
    el("ep-table-title").textContent = t("epTableTitle");
    el("ep-table-subtitle").textContent = t("epTableSubtitle");
    el("th-ep-name").textContent = t("thEpName");
    el("th-ep-public").textContent = t("thEpPublic");
    el("th-ep-local").textContent = t("thEpLocal");
    el("th-ep-device").textContent = t("thEpDevice");
    el("th-ep-traffic").textContent = t("thEpTraffic");
    el("th-ep-status").textContent = t("thEpStatus");
    el("th-ep-action").textContent = t("thAction");
    el("ep-global-settings-title").textContent = t("epGlobalSettingsTitle");
    el("ep-global-settings-subtitle").textContent = t("epGlobalSettingsSubtitle");
    el("ep-setting-enabled-title").textContent = t("epSettingEnabledTitle");
    el("ep-setting-enabled-desc").textContent = t("epSettingEnabledDesc");
    el("ep-setting-max-label").textContent = t("epSettingMaxLabel");
    el("ep-setting-max-desc").textContent = t("epSettingMaxDesc");
    el("ep-settings-save-btn").textContent = t("epSettingsSaveBtn");
    el("ep-dev-perm-title").textContent = t("epDevPermTitle");
    el("ep-dev-perm-subtitle").textContent = t("epDevPermSubtitle");
    el("th-epdev-name").textContent = t("thEpDevName");
    el("th-epdev-count").textContent = t("thEpDevCount");
    el("th-epdev-perm").textContent = t("thEpDevPerm");
    el("th-epdev-action").textContent = t("thAction");
    el("ep-guide-title").textContent = t("epGuideTitle");
    el("ep-guide-desc").textContent = t("epGuideDesc");
    el("ep-guide-step1-title").textContent = t("epGuideStep1Title");
    el("ep-guide-step1-desc").textContent = t("epGuideStep1Desc");
    el("ep-guide-step2-title").textContent = t("epGuideStep2Title");
    el("ep-guide-step2-desc").textContent = t("epGuideStep2Desc");
    el("ep-guide-step3-title").textContent = t("epGuideStep3Title");
    el("ep-guide-step3-desc").textContent = t("epGuideStep3Desc");
    el("ep-guide-close").textContent = t("epGuideClose");

    // Mesh & Devices
    el("mesh-title").textContent = t("meshTitle");
    el("mesh-subtitle").textContent = t("meshSubtitle");
    el("mesh-devices-shortcut").textContent = t("meshDevicesShortcut");
    el("devices-page-title").textContent = t("devicesPageTitle");
    el("devices-page-subtitle").textContent = t("devicesPageSubtitle");
    el("devices-invite-shortcut").textContent = t("meshInviteShortcut");
    el("mesh-filter-pending-exits-btn").textContent = t("meshShowPendingExits");
    el("mesh-dev-clear-filter-btn").textContent = t("meshShowAll");
    el("dev-filter-all").textContent = t("devFilterAll");
    el("dev-filter-online").textContent = t("devFilterOnline");
    el("dev-filter-pending").textContent = t("devFilterPending");
    el("dev-filter-disabled").textContent = t("devFilterDisabled");
    el("device-search-input").placeholder = t("deviceSearchPlaceholder");
    el("devices-title").textContent = t("devicesTitle");
    el("devices-subtitle").textContent = t("devicesSubtitle");
    el("th-dev-name").textContent = t("thDevName");
    el("th-dev-status").textContent = t("thStatus");
    el("th-dev-mesh").textContent = t("thDevMesh");
    el("th-dev-tags").textContent = t("thDevTags");
    el("th-dev-seen").textContent = t("thDevSeen");
    el("th-dev-joined").textContent = t("thDevJoined");
    el("th-dev-tunnels").textContent = t("thDevTunnels");
    el("th-dev-app-ver").textContent = t("thDevAppVer");
    el("th-dev-action").textContent = t("thAction");
    el("dev-detail-title").textContent = t("devDetailTitle");

    el("filter-all").textContent = t("filterAll");
    el("filter-pending").textContent = t("filterPending");
    el("filter-approved").textContent = t("filterApproved");
    el("search-input").placeholder = t("searchPlaceholder");
    el("subnet-clear-dev-btn").textContent = t("subnetClearFilter");
    el("subnets-title").textContent = t("subnetsTitle");
    el("subnets-subtitle").textContent = t("subnetsSubtitle");
    el("th-subnet-cidr").textContent = t("thCidr");
    el("th-subnet-device").textContent = t("thSubnetRouter");
    el("th-subnet-aliases").textContent = t("thSubnetAliases");
    el("th-subnet-status").textContent = t("thSubnetApproval");
    el("th-subnet-action").textContent = t("thAction");

    el("subnet-alias-overlap-alert").textContent = t("subnetAliasOverlap");
    el("subnet-alias-unapproved-alert").textContent = t("subnetAliasNeedSubnet");
    el("subnet-alias-howto").textContent = t("subnetAliasHowTo");
    el("subnet-alias-legacy-label").textContent = t("subnetAliasLegacy");
    el("th-sh-target").textContent = t("thShTarget");
    el("th-sh-alias").textContent = t("thShAlias");
    el("th-sh-action").textContent = t("thAction");
    el("subnet-alias-close").textContent = t("epDetailClose");

    el("svc-list-intro").textContent = t("svcListIntro");
    el("svc-search-input").placeholder = t("svcSearchPlaceholder");
    el("svc-status-all").textContent = t("svcStatusAll");
    el("svc-status-pending").textContent = t("svcStatusPending");
    el("svc-status-confirmed").textContent = t("svcStatusConfirmed");
    el("svc-status-console").textContent = t("svcStatusConsole");
    el("svc-open-modal-btn").textContent = t("svcOpenModalBtn");
    el("services-title").textContent = t("servicesTitle");
    el("services-subtitle").textContent = t("servicesSubtitle");
    el("th-svc-device").textContent = t("thDevice");
    el("th-svc-name").textContent = t("thSvcName");
    el("th-svc-addr").textContent = t("thSvcAddr");
    el("th-svc-target").textContent = t("thSvcTarget");
    el("th-svc-reach").textContent = t("thSvcReach");
    el("th-svc-status").textContent = t("thStatus");
    el("th-svc-note").textContent = t("thSvcNote");
    el("th-svc-action").textContent = t("thAction");
    el("svc-create-title").textContent = t("svcCreateTitle");
    el("svc-create-subtitle").textContent = t("svcCreateSubtitle");
    el("svc-node-label").textContent = t("svcNodeLabel");
    el("svc-name-label").textContent = t("svcNameLabel");
    el("svc-name-hint").textContent = t("svcNameHint");
    el("svc-proto-label").textContent = t("svcProtoLabel");
    el("svc-port-label").textContent = t("svcPortLabel");
    el("svc-target-label").textContent = t("svcTargetLabel");
    el("svc-target-hint").textContent = t("svcTargetHint");
    el("svc-note-label").textContent = t("svcNoteLabel");
    el("svc-note-input").placeholder = t("svcNotePlaceholder");
    el("svc-modal-cancel").textContent = t("confirmCancel");
    el("svc-create-btn").textContent = t("svcCreateBtn");

    // Invites
    el("invites-page-title").textContent = t("invitesPageTitle");
    el("invites-page-subtitle").textContent = t("invitesPageSubtitle");
    el("invite-create-title").textContent = t("inviteCreateTitle");
    el("invite-create-subtitle").textContent = t("inviteCreateSubtitle");
    el("invites-list-title").textContent = t("invitesListTitle");
    el("invites-list-subtitle").textContent = t("invitesListSubtitle");
    el("th-inv-key").textContent = t("thInvKey");
    el("th-inv-uses").textContent = t("thInvUses");
    el("th-inv-expires").textContent = t("thInvExpires");
    el("th-inv-state").textContent = t("thStatus");
    el("th-inv-action").textContent = t("thAction");
    el("invite-note-label").textContent = t("inviteNoteLabel");
    el("invite-uses-label").textContent = t("inviteUsesLabel");
    el("invite-expiry-label").textContent = t("inviteExpiryLabel");
    el("invite-tags-label").textContent = t("inviteTagsLabel");
    el("invite-create-btn").textContent = t("inviteCreateBtn");
    el("invite-secret-title").textContent = t("inviteSecretTitle");
    el("invite-secret-hint").textContent = t("inviteSecretHint");
    el("invite-qr-caption").textContent = t("inviteQrCaption");
    el("invite-qr-img").alt = t("inviteQrAlt");
    el("copy-invite-url-btn").textContent = t("copyUrl");
    el("copy-invite-cmd-btn").textContent = t("copyCmd");
    el("copy-invite-key-btn").textContent = t("copyKey");

    // Settings & Account
    el("settings-title").textContent = t("settingsTitle");
    el("settings-subtitle").textContent = t("settingsSubtitle");
    el("setting-require-device-title").textContent = t("settingRequireDeviceTitle");
    el("setting-require-device-desc").textContent = t("settingRequireDeviceDesc");
    el("setting-auto-subnets-title").textContent = t("settingAutoSubnetsTitle");
    el("setting-auto-subnets-desc").textContent = t("settingAutoSubnetsDesc");
    el("setting-alias-budget-label").textContent = t("settingAliasBudgetLabel");
    el("settings-managed-note").textContent = t("settingsManagedNote");
    el("settings-save-btn").textContent = t("settingsSaveBtn");
    el("account-security-title").textContent = t("accountSecurityTitle");
    el("account-security-subtitle").textContent = t("accountSecuritySubtitle");
    el("sessions-desc").textContent = t("sessionsDesc");
    el("revoke-other-sessions-btn").textContent = t("revokeOtherSessionsBtn");
    el("pw-current-label").textContent = t("pwCurrentLabel");
    el("pw-new-label").textContent = t("pwNewLabel");
    el("pw-save-btn").textContent = t("pwSaveBtn");
    el("confirm-cancel").textContent = t("confirmCancel");
    el("prompt-cancel").textContent = t("confirmCancel");
    el("prompt-ok").textContent = t("promptSave");

    updateNavAndTabBadges();
    updateBreadcrumb();
    if (state.data) renderDashboard();
    if (state.tunnelsData) { renderEndpoints(); renderEndpointSettings(); }
    if (state.namesData) renderEndpointNames();
    renderRightRail();
  }

  function updateNavAndTabBadges() {
    const s = state.data && state.data.summary;
    const pendingSubnets = s ? (s.pending_subnets + (s.pending_aliases || 0)) : 0;
    const pendingDevices = s ? (s.pending_devices + s.pending_exits) : 0;
    const pendingServices = s ? s.pending_services : 0;
    const pendingMesh = pendingSubnets + pendingServices;

    el("mtab-overview").textContent = t("mtabOverview");
    el("mtab-routes").textContent = t("mtabRoutes", pendingSubnets);
    el("mtab-services").textContent = t("mtabServices", pendingServices);
    el("mtab-settings").textContent = t("mtabSettings");

    const meshBadge = el("nav-badge-mesh");
    if (pendingMesh > 0) {
      meshBadge.textContent = String(pendingMesh);
      meshBadge.classList.remove("hidden");
    } else meshBadge.classList.add("hidden");

    const devBadge = el("nav-badge-devices");
    if (pendingDevices > 0) {
      devBadge.textContent = String(pendingDevices);
      devBadge.classList.remove("hidden");
    } else devBadge.classList.add("hidden");

    const epBadge = el("nav-badge-endpoints");
    const epCount = (state.tunnelsData && state.tunnelsData.tunnels) ? state.tunnelsData.tunnels.length : 0;
    if (epCount > 0) {
      epBadge.textContent = String(epCount);
      epBadge.classList.remove("hidden");
    } else epBadge.classList.add("hidden");
  }

  function showToast(message, kind) {
    const box = document.createElement("div");
    box.className = "toast " + (kind === "error" ? "toast-error" : "toast-ok");
    box.textContent = message;
    el("toast-region").appendChild(box);
    setTimeout(() => box.remove(), 4200);
  }

  // check adds a checkbox, off to begin with; confirmChecked() reads it.
  function openConfirm({ title, body, impacts, check, okLabel, okClass }) {
    el("confirm-check").classList.toggle("hidden", !check);
    el("confirm-check-input").checked = false;
    el("confirm-check-label").textContent = check ? check.label : "";
    el("confirm-check-desc").textContent = check ? check.desc : "";
    el("confirm-title").textContent = title;
    el("confirm-body").textContent = body;
    const list = el("confirm-impact-list");
    list.replaceChildren();
    if (impacts && impacts.length > 0) {
      for (const line of impacts) {
        const li = document.createElement("li");
        li.textContent = line;
        list.appendChild(li);
      }
      list.classList.remove("hidden");
    } else list.classList.add("hidden");
    const okBtn = el("confirm-ok");
    okBtn.textContent = okLabel;
    okBtn.className = "btn " + (okClass || "btn-danger");
    el("confirm-modal").classList.remove("hidden");
    return new Promise((resolve) => { state.confirmResolve = resolve; });
  }

  function confirmChecked() { return el("confirm-check-input").checked; }

  function closeConfirm(result) {
    el("confirm-modal").classList.add("hidden");
    if (state.confirmResolve) {
      const fn = state.confirmResolve;
      state.confirmResolve = null;
      fn(result);
    }
  }

  function openPrompt({ title, body, label, value, placeholder }) {
    el("prompt-title").textContent = title;
    el("prompt-body").textContent = body;
    el("prompt-label").textContent = label;
    const input = el("prompt-input");
    input.value = value || "";
    input.placeholder = placeholder || "";
    el("prompt-modal").classList.remove("hidden");
    setTimeout(() => { input.focus(); input.select(); }, 0);
    return new Promise((resolve) => { state.promptResolve = resolve; });
  }

  function closePrompt(result) {
    el("prompt-modal").classList.add("hidden");
    if (state.promptResolve) {
      const fn = state.promptResolve;
      state.promptResolve = null;
      fn(result);
    }
  }

  async function apiFetch(path, options = {}) {
    const headers = new Headers(options.headers || {});
    if (options.body && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");
    if (options.method && options.method !== "GET" && state.csrfToken) headers.set("X-CSRF-Token", state.csrfToken);
    const resp = await fetch(path, { credentials: "same-origin", ...options, headers });
    const text = await resp.text();
    let payload = null;
    try { payload = text ? JSON.parse(text) : null; } catch { payload = { error: text }; }
    if (!resp.ok) {
      const err = new Error((payload && payload.error) || resp.statusText);
      err.status = resp.status;
      err.code = payload && payload.code;
      throw err;
    }
    return payload;
  }

  function formatApiError(err) {
    if (err.code === "route_not_advertised") return t("errRouteWithdrawn");
    if (err.code === "coord_auth_failed") return t("errCoordAuth");
    if (err.code === "name_changed") return t("errNameChanged");
    if (err.code === "no_edge_asks") return t("errNoEdgeAsks");
    if (err.code === "coord_unavailable") return t("errCoordUnavailable");
    if (err.status === 401) return t("errUnauthorized");
    return err.message || t("errGeneric");
  }

  function clearInviteSecret() {
    el("invite-secret-box").classList.add("hidden");
    el("invite-qr-wrap").classList.add("hidden");
    el("invite-qr-img").removeAttribute("src");
    el("invite-url-code").textContent = "";
    el("invite-cmd-code").textContent = "";
    el("invite-key-code").textContent = "";
  }

  function handleUnauthorized() {
    state.csrfToken = "";
    state.data = null;
    state.tunnelsData = null;
    state.namesData = null;
    state.trafficData = null;
    clearInviteSecret();
    showToast(t("errUnauthorized"), "error");
    setView("login");
  }

  function setUserDisplay(name) {
    state.username = name || "admin";
    el("user-pill").textContent = state.username;
    el("user-avatar").textContent = (state.username[0] || "A").toUpperCase();
    el("user-menu-caption").textContent = t("umAdminRole", state.username);
  }

  async function bootstrap() {
    setView("loading");
    try {
      const me = await apiFetch("/api/auth/me");
      state.meshnetID = me.meshnet_id || 1;
      el("meshnet-badge").textContent = t("meshnet", state.meshnetID);
      updateBreadcrumb();
      if (!me.initialized) { setView("setup"); return; }
      if (!me.authenticated) { setView("login"); el("login-password").value = ""; return; }
      setUserDisplay(me.username);
      state.csrfToken = me.csrf_token || "";
      setView("dashboard");
      await loadAllPrimary();
    } catch (err) {
      showToast(formatApiError(err), "error");
      setView("login");
    }
  }

  async function loadAllPrimary() {
    await Promise.allSettled([loadOverview(), loadTunnels(), loadTraffic()]);
    renderRightRail();
  }

  async function loadOverview() {
    el("error-banner").classList.add("hidden");
    try {
      state.data = await apiFetch("/api/overview");
      state.meshnetID = state.data.meshnet_id || state.meshnetID;
      el("meshnet-badge").textContent = t("meshnet", state.meshnetID);
      el("scope-addr").textContent = state.data.public_addr || "";
      syncSettingsForm();
      renderDashboard();
      renderEndpointSettings();
      renderRightRail();
      updateBreadcrumb();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      el("error-banner").textContent = formatApiError(err);
      el("error-banner").classList.remove("hidden");
    }
  }

  async function loadTunnels() {
    try {
      state.tunnelsData = await apiFetch("/api/tunnels");
      updateNavAndTabBadges();
      renderEndpoints();
      renderEndpointSettings();
      if (state.data) renderDevicesTable();
      if (state.activeDetailNodeID > 0 && state.data && !el("device-detail-drawer").classList.contains("hidden")) {
        const dev = (state.data.devices || []).find((d) => d.id === state.activeDetailNodeID);
        if (dev) openDeviceDetail(dev);
      }
      renderRightRail();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
    }
  }

  async function loadEndpointNames() {
    try {
      state.namesData = await apiFetch("/api/endpoint-names");
      renderEndpointNames();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    }
  }

  // decideName sends a decision about addresses (coordinator: core/domain.go).
  async function decideName(req, done) {
    if (state.pendingKeys.has("names")) return;
    state.pendingKeys.add("names");
    renderEndpointNames();
    try {
      await apiFetch("/api/endpoint-names", { method: "POST", body: JSON.stringify(req) });
      showToast(done, "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete("names");
    }
    await loadEndpointNames();
  }

  async function handleEnforceNames() {
    const data = state.namesData;
    if (!data) return;
    const count = (s) => data.names.filter((n) => n.state === s).length;
    const ok = await openConfirm(data.enforced
      ? { title: t("nmAskStopTitle"), body: t("nmAskStopBody"), okLabel: t("nmStopBtn"), okClass: "btn-danger" }
      : { title: t("nmAskEnforceTitle"), body: t("nmAskEnforceBody", count("contested"), count("reserved")), okLabel: t("nmEnforceBtn"), okClass: "btn-primary" });
    if (!ok) return;
    await decideName({ action: data.enforced ? "stop-enforcing" : "enforce" }, t(data.enforced ? "nmStoppedToast" : "nmEnforcedToast"));
  }

  async function handleNameAction(n, action, node) {
    const ask = {
      assign: ["nmAskAssignTitle", "nmAskAssignBody", "nmConfirm", "btn-primary"],
      reserve: ["nmAskReserveTitle", "nmAskReserveBody", "nmReserve", "btn-danger"],
      release: ["nmAskReleaseTitle", "nmAskReleaseBody", "nmRelease", "btn-danger"]
    }[action];
    if (ask) {
      const ok = await openConfirm({
        title: t(ask[0]),
        body: t(ask[1], n.name, node ? node.name || `#${node.id}` : ""),
        okLabel: t(ask[2]),
        okClass: ask[3]
      });
      if (!ok) { renderEndpointNames(); return; }
    }
    await decideName({ action, name: n.name, expected: n.expected, node_id: node ? node.id : 0 }, t("nmDone", n.name));
  }

  function renderEndpointNames() {
    const data = state.namesData;
    if (!data) return;
    const busy = state.pendingKeys.has("names");
    const count = (s) => data.names.filter((n) => n.state === s).length;
    el("nm-enforce-panel").classList.toggle("hidden", !data.supported);
    const by = data.enforced ? Date.parse(data.enforced_by) : NaN;
    el("nm-enforce-desc").textContent = Number.isFinite(by)
      ? t("nmEnforceStarting", new Date(by).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }))
      : t(data.enforced ? "nmEnforceOn" : "nmEnforceOff");
    clearTimeout(state.namesTimer);
    if (Number.isFinite(by)) state.namesTimer = setTimeout(loadEndpointNames, Math.min(Math.max(by - Date.now(), 0) + 5000, 600000));
    const toggle = el("nm-enforce-btn");
    toggle.textContent = busy ? t("working") : t(data.enforced ? "nmStopBtn" : "nmEnforceBtn");
    toggle.className = data.enforced ? "btn btn-danger-outline" : "btn btn-primary";
    toggle.disabled = busy;
    el("nm-table-subtitle").textContent = data.supported ? t("nmTableSubtitle", count("contested"), count("pending"), data.enforced) : "";
    const all = el("nm-confirm-all-btn");
    all.classList.toggle("hidden", !data.names.some((n) => n.state === "pending" && !n.until));
    all.disabled = busy;
    const empty = el("nm-empty");
    empty.textContent = t(data.supported ? "nmEmpty" : "nmUnsupported");
    empty.classList.toggle("hidden", data.names.length > 0);

    const badges = {
      pending: ["nmStatePending", "badge-pending"],
      confirmed: ["nmStateConfirmed", "badge-approved"],
      contested: ["nmStateContested", "badge-danger"],
      reserved: ["nmStateReserved", "badge-offline"]
    };
    const nodes = (state.data && state.data.devices) || [];
    const tbody = el("nm-tbody");
    tbody.replaceChildren();
    for (const n of data.names) {
      const tr = document.createElement("tr");
      const cell = (text) => {
        const td = document.createElement("td");
        if (text !== undefined) td.textContent = text;
        tr.appendChild(td);
        return td;
      };
      const address = cell();
      const code = document.createElement("code");
      code.textContent = n.name;
      address.appendChild(code);
      const [label, variant] = badges[n.state] || [n.state, "badge-info"];
      const st = cell();
      st.appendChild(makeBadge(t(label), variant));
      if (n.until) {
        const note = document.createElement("div");
        note.className = "muted small";
        note.textContent = t("nmAuto", new Date(n.until).toLocaleString());
        st.appendChild(note);
      }
      cell(n.devices.map((d) => d.id ? d.name || `#${d.id}` : t("nmDeviceGone", d.name)).join(", ") || t("nmNobody"));
      cell(new Date(n.since).toLocaleString());
      const act = cell();
      act.className = "col-action";
      const links = document.createElement("div");
      links.className = "action-links";
      if (n.state === "pending") links.appendChild(makeLinkAction(t("nmConfirm"), () => handleNameAction(n, "confirm"), { disabled: busy }));
      if (n.state !== "reserved") links.appendChild(makeLinkAction(t("nmReserve"), () => handleNameAction(n, "reserve"), { disabled: busy }));
      if (n.expected) links.appendChild(makeLinkAction(t("nmRelease"), () => handleNameAction(n, "release"), { variant: "link-action-danger", disabled: busy }));
      const pick = document.createElement("select");
      pick.className = "select-compact";
      pick.disabled = busy;
      pick.setAttribute("aria-label", `${t("nmAssignTo")} ${n.name}`);
      pick.add(new Option(t("nmAssignTo"), ""));
      for (const d of nodes) pick.add(new Option(d.name || `#${d.id}`, String(d.id)));
      pick.addEventListener("change", () => {
        const node = nodes.find((d) => String(d.id) === pick.value);
        if (node) handleNameAction(n, "assign", node);
      });
      links.appendChild(pick);
      act.appendChild(links);
      tbody.appendChild(tr);
    }
  }

  async function loadTraffic() {
    try {
      let tz = "";
      try { tz = Intl.DateTimeFormat().resolvedOptions().timeZone || ""; } catch {}
      const offsetMin = -new Date().getTimezoneOffset();
      const qs = new URLSearchParams({ days: "14", offset_min: String(offsetMin) });
      if (tz) qs.set("tz", tz);
      state.trafficData = await apiFetch("/api/traffic?" + qs.toString());
      renderRightRail();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
    }
  }

  function syncSettingsForm() {
    if (!state.data || !state.data.settings) return;
    el("setting-require-device").checked = !!state.data.settings.require_device_approval;
    el("setting-auto-subnets").checked = !!state.data.settings.auto_approve_routes;
    el("setting-alias-budget").value = String(state.data.settings.alias_addr_budget || 0);
    const u = state.data.usage || {};
    el("setting-alias-budget-desc").textContent = t("settingAliasBudgetDesc", u.alias_used_addrs || 0, u.alias_budget_addrs || 0);
    el("sessions-title").textContent = t("sessionsTitle", state.data.active_sessions || 1);
  }

  function endpointSettings() {
    const s = state.tunnelsData && state.tunnelsData.settings;
    return {
      enabled: s ? s.enabled !== false : true,
      disabled_node_ids: (s && Array.isArray(s.disabled_node_ids)) ? s.disabled_node_ids : [],
      max_tunnels_per_node: (s && Number.isFinite(s.max_tunnels_per_node)) ? s.max_tunnels_per_node : 0
    };
  }

  function makeBadge(text, variant) {
    const span = document.createElement("span");
    span.className = "badge " + variant;
    span.textContent = text;
    return span;
  }

  function makeTypeBadge(type) {
    const ty = String(type || "").toLowerCase();
    const span = document.createElement("span");
    const cls = ["http", "https", "tcp", "udp", "sni"].includes(ty) ? "type-" + ty : "type-sni";
    span.className = "type-badge " + cls;
    span.textContent = (ty || "TCP").toUpperCase();
    return span;
  }

  function makeLegendItem(toneClass, text) {
    const span = document.createElement("span");
    span.className = "ov-legend-item";
    const dot = document.createElement("i");
    dot.className = "ov-dot " + toneClass;
    span.append(dot, document.createTextNode(text));
    return span;
  }

  function renderStateBarSVG(svg, segments) {
    svg.replaceChildren();
    const total = segments.reduce((acc, s) => acc + (s.count > 0 ? s.count : 0), 0);
    if (total <= 0) return;
    let x = 0;
    for (const seg of segments) {
      if (!seg.count || seg.count <= 0) continue;
      const w = (seg.count / total) * 100;
      svg.appendChild(svgEl("rect", {
        x: x.toFixed(2),
        y: 0,
        width: Math.max(w - 0.6, 0.8).toFixed(2),
        height: 6,
        class: seg.tone
      }));
      x += w;
    }
  }

  function renderRightRail() {
    const s = state.data && state.data.summary;
    const devVal = el("rail-devices-val");
    const devFoot = el("rail-devices-foot");
    devFoot.replaceChildren();
    if (s) {
      const offline = Math.max(s.total_devices - s.online_devices - s.disabled_devices, 0);
      devVal.replaceChildren(
        document.createTextNode(String(s.online_devices)),
        (() => { const sm = document.createElement("small"); sm.textContent = `/ ${s.total_devices}`; return sm; })()
      );
      renderStateBarSVG(el("rail-devices-bar"), [
        { count: s.online_devices, tone: "tone-ok" },
        { count: s.pending_devices, tone: "tone-warn" },
        { count: s.disabled_devices, tone: "tone-err" },
        { count: offline, tone: "tone-off" }
      ]);
      devFoot.appendChild(makeLegendItem("tone-ok", t("kpiDevicesOnline", s.online_devices)));
      if (s.pending_devices > 0) devFoot.appendChild(makeLegendItem("tone-warn", t("kpiDevicesPending", s.pending_devices)));
      if (s.disabled_devices > 0) devFoot.appendChild(makeLegendItem("tone-err", t("kpiDevicesDisabled", s.disabled_devices)));
      if (offline > 0) devFoot.appendChild(makeLegendItem("tone-off", t("kpiDevicesOffline", offline)));
    }

    const tList = (state.tunnelsData && state.tunnelsData.tunnels) || [];
    const edges = (state.tunnelsData && state.tunnelsData.edges) || [];
    const epSet = endpointSettings();
    const epOnline = tList.filter((x) => x.status === "online" && x.node_online).length;
    const epPending = tList.filter((x) => x.status === "pending").length;
    const epOffline = Math.max(tList.length - epOnline - epPending, 0);
    const epVal = el("rail-endpoints-val");
    const epFoot = el("rail-endpoints-foot");
    const epTrafficEl = el("rail-endpoints-traffic");
    const tr = state.trafficData;
    epTrafficEl.textContent = (tr && !tr.unavailable) ? t("railEpMonthTraffic", formatBytes(tr.month_tunnel || 0)) : "";
    epFoot.replaceChildren();
    epVal.replaceChildren(
      document.createTextNode(String(epOnline)),
      (() => { const sm = document.createElement("small"); sm.textContent = `/ ${tList.length}`; return sm; })()
    );
    renderStateBarSVG(el("rail-endpoints-bar"), [
      { count: epOnline, tone: "tone-ok" },
      { count: epPending, tone: "tone-warn" },
      { count: epOffline, tone: "tone-off" }
    ]);
    if (!epSet.enabled) {
      epFoot.appendChild(makeLegendItem("tone-warn", t("kpiEndpointsPaused")));
    } else if (edges.length === 0 && tList.length === 0) {
      epFoot.textContent = t("kpiEndpointsNoEdge");
    } else {
      epFoot.appendChild(makeLegendItem("tone-ok", t("kpiEndpointsOnline", epOnline)));
      if (epPending > 0) epFoot.appendChild(makeLegendItem("tone-warn", t("kpiEndpointsPending", epPending)));
      if (epOffline > 0) epFoot.appendChild(makeLegendItem("tone-off", t("kpiEndpointsOffline", epOffline)));
    }

    const attnList = el("rail-attn-list");
    const attnBadge = el("rail-attn-badge");
    attnList.replaceChildren();
    if (s) {
      const totalP = s.pending_devices + s.pending_subnets + s.pending_exits + (s.pending_aliases || 0) + s.pending_services;
      attnBadge.textContent = String(totalP);
      attnBadge.classList.toggle("hidden", totalP === 0);

      const attnItems = [];
      if (s.pending_devices > 0) attnItems.push({ text: t("ovAttnPendingDevices", s.pending_devices), badge: s.pending_devices, go: () => { state.meshDeviceFilter = 0; state.meshPendingExitsOnly = false; setDevStatusFilter("pending"); setPage("devices"); } });
      if (s.pending_exits > 0) attnItems.push({ text: t("ovAttnPendingExits", s.pending_exits), badge: s.pending_exits, go: () => { state.meshDeviceFilter = 0; state.meshPendingExitsOnly = true; setDevStatusFilter("all"); setPage("devices"); renderDevicesTable(); } });
      if (s.pending_subnets > 0) attnItems.push({ text: t("ovAttnPendingSubnets", s.pending_subnets), badge: s.pending_subnets, go: () => { state.subnetDeviceFilter = 0; setPage("mesh", "routes"); renderSubnetsTable(); } });
      if ((s.pending_aliases || 0) > 0) attnItems.push({ text: t("ovAttnPendingAliases", s.pending_aliases), badge: s.pending_aliases, go: () => { state.subnetDeviceFilter = 0; setPage("mesh", "routes"); renderSubnetsTable(); } });
      if (s.pending_services > 0) attnItems.push({ text: t("ovAttnPendingServices", s.pending_services), badge: s.pending_services, go: () => { state.svcDeviceFilter = 0; state.svcStatusFilter = "pending"; el("svc-status-filter").value = "pending"; setPage("mesh", "services"); syncServiceDeviceFilter(); renderServicesTable(); } });
      if (state.tunnelsData && state.tunnelsData.supported && !epSet.enabled) {
        attnItems.push({ text: t("ovAttnEpDisabled"), badge: null, go: () => setPage("endpoints", "settings") });
      }
      if (state.tunnelsData && state.tunnelsData.supported && edges.length === 0) {
        attnItems.push({ text: t("ovAttnNoEdge"), badge: null, go: () => { setPage("endpoints", "list"); el("endpoint-guide-modal").classList.remove("hidden"); } });
      }
      if (attnItems.length === 0) {
        el("rail-attn-card").classList.add("is-clear");
        const okDiv = document.createElement("div");
        okDiv.className = "attn-ok";
        okDiv.textContent = t("ovAttnAllClear");
        attnList.appendChild(okDiv);
      } else {
        el("rail-attn-card").classList.remove("is-clear");
        for (const item of attnItems) {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "attn-item";
          const lbl = document.createElement("span");
          lbl.textContent = item.text;
          btn.appendChild(lbl);
          if (item.badge != null) btn.appendChild(makeBadge(String(item.badge), "badge-pending"));
          btn.addEventListener("click", item.go);
          attnList.appendChild(btn);
        }
      }
    }

    const kv = el("rail-server-kv");
    kv.replaceChildren();
    const edgeLabel = edges.length > 0 ? edges[0].addr : t("srvNotSet");
    const usage = (state.data && state.data.usage) || {};
    const meshSet = (state.data && state.data.settings) || {};
    const rows = [
      [t("srvPublicAddr"), (state.data && state.data.public_addr) || t("srvNotSet"), true],
      [t("srvEdgeAddr"), edgeLabel, true],
      [t("srvEpSwitch"), epSet.enabled ? t("srvEpOn") : t("srvEpOff"), false],
      [t("srvDevicePolicy"), meshSet.require_device_approval ? t("srvPolicyManual") : t("srvPolicyAuto"), false],
      [t("srvSubnetPolicy"), meshSet.auto_approve_routes ? t("srvPolicyAuto") : t("srvPolicyManual"), false],
      [t("srvAliasPool"), usage.alias_budget_addrs > 0 ? `${usage.alias_used_addrs || 0} / ${usage.alias_budget_addrs}` : String(usage.alias_used_addrs || 0), false],
      [t("srvInvites"), String(s ? s.active_invites : 0), false]
    ];
    for (const [k, v, mono] of rows) {
      const r = document.createElement("div");
      r.className = "kv-row";
      const kl = document.createElement("span");
      kl.className = "kv-label";
      kl.textContent = k;
      const vl = document.createElement("span");
      vl.className = "kv-val" + (mono ? " mono" : "");
      vl.textContent = v;
      r.append(kl, vl);
      kv.appendChild(r);
    }
  }

  // ===== Endpoints (List + Detail Modal + Settings) =========================
  function renderEndpointStatusBadge(ep) {
    if (ep.status === "online" && ep.node_online) return makeBadge(t("epStatusOnline"), "badge-online");
    if (ep.status === "pending" && ep.node_online) return makeBadge(t("epStatusPending"), "badge-pending");
    return makeBadge(t("epStatusOffline"), "badge-offline");
  }

  function renderPublicAddrNode(ep, withCopy) {
    const addr = String(ep.public_addr || "").trim();
    const wrap = document.createElement("div");
    wrap.className = "addr-cell";
    if (!addr) {
      const dash = document.createElement("span");
      dash.className = "faint";
      dash.textContent = "—";
      wrap.appendChild(dash);
      return wrap;
    }
    let targetNode;
    if (/^https?:\/\//i.test(addr)) {
      const a = document.createElement("a");
      a.className = "addr-link";
      a.href = addr;
      a.target = "_blank";
      a.rel = "noopener noreferrer";
      a.textContent = addr;
      targetNode = a;
    } else {
      const sp = document.createElement("span");
      sp.className = "cidr-code";
      sp.textContent = addr;
      targetNode = sp;
    }
    wrap.appendChild(targetNode);
    if (withCopy) {
      const cbtn = document.createElement("button");
      cbtn.type = "button";
      cbtn.className = "btn btn-ghost btn-sm";
      cbtn.textContent = t("epCopyBtn");
      cbtn.addEventListener("click", () => copyText(addr, targetNode));
      wrap.appendChild(cbtn);
    }
    return wrap;
  }

  function syncEndpointDeviceFilter(tunnels) {
    const sel = el("ep-device-select");
    const prev = state.epDeviceFilter;
    sel.replaceChildren();
    const allOpt = document.createElement("option");
    allOpt.value = "all";
    allOpt.textContent = t("epDeviceAll");
    sel.appendChild(allOpt);
    const seen = new Map();
    for (const ep of tunnels) {
      if (!seen.has(ep.node_id)) seen.set(ep.node_id, ep.node_name || `#${ep.node_id}`);
    }
    for (const [id, name] of Array.from(seen.entries()).sort((a, b) => a[1].localeCompare(b[1]))) {
      const o = document.createElement("option");
      o.value = String(id);
      o.textContent = name;
      sel.appendChild(o);
    }
    if (prev !== "all" && seen.has(Number(prev))) sel.value = prev;
    else { state.epDeviceFilter = "all"; sel.value = "all"; }
  }

  function openEndpointDetail(ep) {
    const epSet = endpointSettings();
    const blocked = epSet.disabled_node_ids.includes(ep.node_id);
    const dev = ((state.data && state.data.devices) || []).find((d) => d.id === ep.node_id);

    el("ep-detail-title").textContent = t("epDetailTitle", ep.name);
    el("ep-detail-subtitle").textContent = t("epDetailSubtitle");

    const kv = el("ep-detail-kv");
    kv.replaceChildren();
    const addRow = (label, content) => {
      const dt = document.createElement("dt");
      dt.textContent = label;
      const dd = document.createElement("dd");
      if (typeof content === "string") dd.textContent = content;
      else dd.appendChild(content);
      kv.append(dt, dd);
    };

    const typeStatus = document.createElement("div");
    typeStatus.className = "device-title-row";
    typeStatus.append(makeTypeBadge(ep.type), renderEndpointStatusBadge(ep));
    addRow(t("thEpStatus"), typeStatus);
    addRow(t("thEpPublic"), renderPublicAddrNode(ep, true));
    addRow(t("thEpLocal"), (() => { const sp = document.createElement("span"); sp.className = "cidr-code"; sp.textContent = ep.local_addr || "—"; return sp; })());

    const devInfo = document.createElement("div");
    devInfo.className = "device-title-row";
    const devName = document.createElement("span");
    devName.className = "device-name";
    devName.textContent = `${ep.node_name || `#${ep.node_id}`}${dev && dev.overlay ? ` (${dev.overlay})` : ""}`;
    devInfo.append(devName, makeBadge(ep.node_online ? t("online") : t("offline"), ep.node_online ? "badge-online" : "badge-offline"));
    addRow(t("thEpDevice"), devInfo);

    addRow(t("epDetailDevicePerm"), makeBadge(blocked ? t("epPermBlocked") : t("epPermAllowed"), blocked ? "badge-danger" : "badge-approved"));
    addRow(t("thEpTraffic"), formatBytes(ep.traffic_30d || 0));
    addRow(t("epDetailFirstSeen"), ep.first_seen ? new Date(ep.first_seen).toLocaleString() : "—");
    addRow(t("epDetailLastReported"), ep.reported_at ? new Date(ep.reported_at).toLocaleString() : "—");

    const actions = el("ep-detail-actions");
    actions.replaceChildren();

    const goDevBtn = document.createElement("button");
    goDevBtn.type = "button";
    goDevBtn.className = "btn btn-ghost";
    goDevBtn.textContent = t("epDetailGoDevice");
    goDevBtn.addEventListener("click", () => {
      el("endpoint-detail-modal").classList.add("hidden");
      goToMeshDevice(ep.node_id);
    });

    const togglePermBtn = document.createElement("button");
    togglePermBtn.type = "button";
    togglePermBtn.className = blocked ? "btn btn-primary" : "btn btn-danger-outline";
    togglePermBtn.textContent = blocked ? t("epDetailEnableDev") : t("epDetailDisableDev");
    togglePermBtn.addEventListener("click", async () => {
      await handleToggleDeviceEndpoints(ep.node_id, ep.node_name || `#${ep.node_id}`, blocked);
      openEndpointDetail(ep);
    });

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.className = "btn btn-primary";
    closeBtn.textContent = t("epDetailClose");
    closeBtn.addEventListener("click", () => el("endpoint-detail-modal").classList.add("hidden"));

    actions.append(goDevBtn, togglePermBtn, closeBtn);
    el("endpoint-detail-modal").classList.remove("hidden");
  }

  function renderEndpoints() {
    const d = state.tunnelsData;
    const tbody = el("endpoints-tbody");
    const empty = el("endpoints-empty");
    const noEdgeBanner = el("ep-no-edge-banner");
    const disBanner = el("ep-disabled-banner");
    const summaryPill = el("ep-summary-pill");
    const purgeBtn = el("ep-purge-offline-btn");
    tbody.replaceChildren();

    if (!d) return;
    const epSet = endpointSettings();
    const edges = d.edges || [];
    disBanner.classList.toggle("hidden", d.supported === false || epSet.enabled);
    noEdgeBanner.classList.toggle("hidden", d.supported === false || edges.length > 0);

    const all = d.tunnels || [];
    syncEndpointDeviceFilter(all);
    const onlineCount = all.filter((x) => x.status === "online" && x.node_online).length;
    const offlineCount = all.length - onlineCount;
    summaryPill.textContent = t("epSummaryPill", onlineCount, all.length);
    purgeBtn.textContent = t("epPurgeOfflineBtn", offlineCount);
    purgeBtn.disabled = d.supported === false || offlineCount === 0;

    if (edges.length > 0) {
      el("ep-guide-edge-code").textContent = edges.map((e) =>
        `${e.addr}  (${e.trust === "pinned" ? `${t("edgeTrustPinned")}: ${e.pin}` : t("edgeTrustSystem")})`
      ).join("\n");
    } else {
      el("ep-guide-edge-code").textContent = t("epGuideNoEdgeCode");
    }

    if (d.supported === false) {
      empty.textContent = t("epEmptyUnsupported");
      empty.classList.remove("hidden");
      return;
    }

    const q = state.epQuery.trim().toLowerCase();
    const filtered = all.filter((ep) => {
      const effOnline = ep.status === "online" && ep.node_online;
      if (state.epStatusFilter === "online" && !effOnline) return false;
      if (state.epStatusFilter === "offline" && effOnline) return false;
      if (state.epTypeFilter !== "all" && String(ep.type || "").toLowerCase() !== state.epTypeFilter) return false;
      if (state.epDeviceFilter !== "all" && String(ep.node_id) !== state.epDeviceFilter) return false;
      if (!q) return true;
      return [ep.name, ep.type, ep.public_addr, ep.local_addr, ep.node_name]
        .filter(Boolean)
        .some((v) => String(v).toLowerCase().includes(q));
    });

    if (filtered.length === 0) {
      empty.textContent = t("epEmpty");
      empty.classList.remove("hidden");
      return;
    }
    empty.classList.add("hidden");

    for (const ep of filtered) {
      const tr = document.createElement("tr");
      const blocked = epSet.disabled_node_ids.includes(ep.node_id);

      const tdName = document.createElement("td");
      const titleRow = document.createElement("div");
      titleRow.className = "device-title-row";
      titleRow.append(
        makeTypeBadge(ep.type),
        (() => { const sp = document.createElement("span"); sp.className = "device-name"; sp.textContent = ep.name; return sp; })()
      );
      tdName.appendChild(titleRow);

      const tdPub = document.createElement("td");
      tdPub.appendChild(renderPublicAddrNode(ep, true));

      const tdLoc = document.createElement("td");
      tdLoc.className = "cidr-code";
      tdLoc.textContent = ep.local_addr || "—";

      const tdDev = document.createElement("td");
      const devWrap = document.createElement("div");
      devWrap.className = "device-title-row";
      const devBtn = document.createElement("button");
      devBtn.type = "button";
      devBtn.className = "link-btn";
      devBtn.textContent = ep.node_name || `#${ep.node_id}`;
      devBtn.addEventListener("click", () => goToMeshDevice(ep.node_id));
      devWrap.append(devBtn, makeBadge(ep.node_online ? t("online") : t("offline"), ep.node_online ? "badge-online" : "badge-offline"));
      if (blocked) devWrap.appendChild(makeBadge(t("epDeviceBlockedBadge"), "badge-danger"));
      tdDev.appendChild(devWrap);

      const tdTraffic = document.createElement("td");
      tdTraffic.className = "cidr-code";
      tdTraffic.textContent = formatBytes(ep.traffic_30d || 0);

      const tdStatus = document.createElement("td");
      tdStatus.appendChild(renderEndpointStatusBadge(ep));

      const tdAct = document.createElement("td");
      tdAct.className = "col-action";
      const actRow = document.createElement("div");
      actRow.className = "action-row";
      const detBtn = document.createElement("button");
      detBtn.type = "button";
      detBtn.className = "btn btn-ghost btn-sm";
      detBtn.textContent = t("epDetailBtn");
      detBtn.addEventListener("click", () => openEndpointDetail(ep));
      actRow.appendChild(detBtn);

      const key = `ep:${ep.node_id}:${ep.name}`;
      const busy = state.pendingKeys.has(key);
      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "btn btn-danger-outline btn-sm";
      delBtn.disabled = busy;
      delBtn.textContent = busy ? t("working") : t("epCleanBtn");
      delBtn.addEventListener("click", () => handleDeleteEndpoint(ep));
      actRow.appendChild(delBtn);
      tdAct.appendChild(actRow);

      tr.append(tdName, tdPub, tdLoc, tdDev, tdTraffic, tdStatus, tdAct);
      tbody.appendChild(tr);
    }
  }

  function renderEndpointSettings() {
    const epSet = endpointSettings();
    const supported = !state.tunnelsData || state.tunnelsData.supported !== false;
    el("ep-setting-enabled").checked = epSet.enabled;
    el("ep-setting-max-input").value = String(epSet.max_tunnels_per_node || 0);
    el("ep-settings-save-btn").disabled = !supported;

    // Per-device endpoint permissions table
    const tbody = el("ep-dev-perm-tbody");
    const empty = el("ep-dev-perm-empty");
    tbody.replaceChildren();
    const devices = (state.data && state.data.devices) || [];
    const tunnels = (state.tunnelsData && state.tunnelsData.tunnels) || [];
    const countByNode = new Map();
    for (const tn of tunnels) countByNode.set(tn.node_id, (countByNode.get(tn.node_id) || 0) + 1);

    if (devices.length === 0) {
      empty.textContent = t("epDevPermEmpty");
      empty.classList.remove("hidden");
    } else {
      empty.classList.add("hidden");
      for (const dev of devices) {
        const tr = document.createElement("tr");
        const blocked = epSet.disabled_node_ids.includes(dev.id);

        const tdDev = document.createElement("td");
        const cell = document.createElement("div");
        cell.className = "device-cell";
        const row = document.createElement("div");
        row.className = "device-title-row";
        const nm = document.createElement("span");
        nm.className = "device-name";
        nm.textContent = dev.name || `#${dev.id}`;
        row.append(nm, makeBadge(dev.online ? t("online") : t("offline"), dev.online ? "badge-online" : "badge-offline"));
        const meta = document.createElement("div");
        meta.className = "device-meta";
        meta.textContent = dev.overlay || "";
        cell.append(row, meta);
        tdDev.appendChild(cell);

        const tdCnt = document.createElement("td");
        tdCnt.textContent = String(countByNode.get(dev.id) || 0);

        const tdPerm = document.createElement("td");
        tdPerm.appendChild(makeBadge(blocked ? t("epPermBlocked") : t("epPermAllowed"), blocked ? "badge-danger" : "badge-approved"));

        const tdAct = document.createElement("td");
        tdAct.className = "col-action";
        const key = `epdev:${dev.id}`;
        const busy = state.pendingKeys.has(key);
        const btn = document.createElement("button");
        btn.type = "button";
        btn.disabled = busy || !supported;
        btn.className = blocked ? "btn btn-primary btn-sm" : "btn btn-danger-outline btn-sm";
        btn.textContent = busy ? t("working") : (blocked ? t("epPermEnableBtn") : t("epPermDisableBtn"));
        btn.addEventListener("click", () => handleToggleDeviceEndpoints(dev.id, dev.name || `#${dev.id}`, blocked));
        tdAct.appendChild(btn);

        tr.append(tdDev, tdCnt, tdPerm, tdAct);
        tbody.appendChild(tr);
      }
    }
  }

  // ===== Mesh Helpers & Tables ==============================================
  function isExitCIDR(cidr) {
    return cidr === "0.0.0.0/0" || cidr === "::/0";
  }

  function stripHost32(cidr) {
    return String(cidr || "").replace(/\/32$/, "");
  }

  function parseIPv4Prefix(raw) {
    const s = String(raw || "").trim();
    if (!s || s.includes(":")) return null;
    const parts = s.split("/");
    if (parts.length > 2) return null;
    const octets = parts[0].split(".");
    if (octets.length !== 4) return null;
    let ip = 0;
    for (const o of octets) {
      if (!/^\d+$/.test(o)) return null;
      const n = Number(o);
      if (n < 0 || n > 255) return null;
      ip = ((ip << 8) | n) >>> 0;
    }
    const bits = parts.length === 2 ? Number(parts[1]) : 32;
    if (!Number.isInteger(bits) || bits < 0 || bits > 32) return null;
    const mask = bits === 0 ? 0 : (0xffffffff << (32 - bits)) >>> 0;
    return { ip: (ip & mask) >>> 0, mask, bits };
  }

  function ipv4Within(hostRaw, subnetRaw) {
    const h = parseIPv4Prefix(hostRaw);
    const s = parseIPv4Prefix(subnetRaw);
    if (!h || !s) return false;
    return h.bits >= s.bits && ((h.ip & s.mask) >>> 0) === s.ip;
  }

  function ipv4PrefixesOverlap(aRaw, bRaw) {
    const a = parseIPv4Prefix(aRaw);
    const b = parseIPv4Prefix(bRaw);
    if (!a || !b) return false;
    const minMask = a.bits <= b.bits ? a.mask : b.mask;
    return ((a.ip & minMask) >>> 0) === ((b.ip & minMask) >>> 0);
  }

  function tagShortLabel(tag) {
    return String(tag || "").replace(/^tag:/i, "");
  }

  function toTagSelector(raw) {
    const clean = String(raw || "").trim().toLowerCase().replace(/^tag:/, "");
    if (!clean) return "";
    return `tag:${clean}`;
  }

  function isLoopbackTarget(raw) {
    const s = String(raw || "").trim();
    if (!s) return true;
    let host = "";
    let portStr = "";
    if (s.startsWith("[")) {
      const idx = s.indexOf("]:");
      if (idx < 0) return false;
      host = s.slice(1, idx).toLowerCase();
      portStr = s.slice(idx + 2);
    } else {
      const idx = s.lastIndexOf(":");
      if (idx <= 0) return false;
      host = s.slice(0, idx).toLowerCase();
      portStr = s.slice(idx + 1);
    }
    if (!/^\d+$/.test(portStr)) return false;
    const port = Number(portStr);
    if (port < 1 || port > 65535) return false;
    if (host === "localhost" || host === "::1") return true;
    const octets = host.split(".");
    if (octets.length !== 4) return false;
    if (octets[0] !== "127") return false;
    return octets.every((o) => /^\d+$/.test(o) && Number(o) >= 0 && Number(o) <= 255);
  }

  function formatOS(os) {
    const v = String(os || "").trim().toLowerCase();
    if (!v) return "";
    const map = { linux: "Linux", windows: "Windows", darwin: "macOS", macos: "macOS", android: "Android", ios: "iOS", openwrt: "OpenWrt", freebsd: "FreeBSD" };
    return map[v] || os;
  }

  function formatRelativeTime(iso) {
    if (!iso) return "—";
    const ms = Date.parse(iso);
    if (!Number.isFinite(ms)) return "—";
    const diffSec = Math.max(0, Math.floor((Date.now() - ms) / 1000));
    if (diffSec < 10) return t("timeJustNow");
    if (diffSec < 60) return t("timeSecAgo", diffSec);
    const diffMin = Math.floor(diffSec / 60);
    if (diffMin < 60) return t("timeMinAgo", diffMin);
    const diffHour = Math.floor(diffMin / 60);
    if (diffHour < 24) return t("timeHourAgo", diffHour);
    return t("timeDayAgo", Math.floor(diffHour / 24));
  }

  function formatJoinedDate(iso) {
    if (!iso) return "—";
    const ms = Date.parse(iso);
    if (!Number.isFinite(ms)) return "—";
    try {
      return new Date(ms).toLocaleDateString(state.lang === "zh" ? "zh-CN" : "en-US", {
        year: "numeric", month: "2-digit", day: "2-digit"
      });
    } catch {
      return new Date(ms).toISOString().slice(0, 10);
    }
  }

  function makeIconBtn(svgPathD, title, onClick) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "inline-edit-btn";
    btn.title = title;
    btn.setAttribute("aria-label", title);
    const svg = svgEl("svg", { viewBox: "0 0 16 16", fill: "none", "aria-hidden": "true" });
    svg.appendChild(svgEl("path", {
      d: svgPathD,
      stroke: "currentColor",
      "stroke-width": "1.5",
      "stroke-linecap": "round",
      "stroke-linejoin": "round"
    }));
    btn.appendChild(svg);
    btn.addEventListener("click", onClick);
    return btn;
  }

  function makeCopyCode(copyVal, displayVal) {
    const wrap = document.createElement("div");
    wrap.className = "addr-cell";
    const code = document.createElement("span");
    code.className = "cidr-code";
    code.textContent = displayVal || copyVal;
    wrap.appendChild(code);
    if (copyVal) {
      wrap.appendChild(makeIconBtn(
        "M5.5 5.5V3.2A1.2 1.2 0 0 1 6.7 2h6.1A1.2 1.2 0 0 1 14 3.2v6.1a1.2 1.2 0 0 1-1.2 1.2h-2.3M3.2 5.5h6.1A1.2 1.2 0 0 1 10.5 6.7v6.1A1.2 1.2 0 0 1 9.3 14H3.2A1.2 1.2 0 0 1 2 12.8V6.7a1.2 1.2 0 0 1 1.2-1.2Z",
        t("epCopyBtn"),
        () => copyText(copyVal, code)
      ));
    }
    return wrap;
  }

  function makeLinkAction(label, onClick, opts = {}) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "link-action" + (opts.variant ? " " + opts.variant : "");
    btn.disabled = !!opts.disabled;
    btn.appendChild(document.createTextNode(label));
    if (opts.dot) {
      const dot = document.createElement("i");
      dot.className = "link-dot";
      btn.appendChild(dot);
    }
    if (opts.badgeCount > 0) {
      const cnt = document.createElement("span");
      cnt.className = "link-badge-count";
      cnt.textContent = String(opts.badgeCount);
      btn.appendChild(cnt);
    }
    btn.addEventListener("click", onClick);
    return btn;
  }

  function deviceExitInfo(d) {
    const adv = (d.advertised_routes || []).filter(isExitCIDR);
    const app = (d.approved_routes || []).filter(isExitCIDR);
    const pending = adv.filter((r) => !app.includes(r));
    const hasAny = adv.length > 0 || app.length > 0;
    const isApproved = hasAny && pending.length === 0 && app.length > 0;
    return { adv, app, pending, hasAny, isApproved };
  }

  function getSubnetHostAliases(item) {
    const all = (state.data && state.data.aliases) || [];
    return all.filter((a) => a.node_id === item.node_id && ipv4Within(a.host, item.route));
  }

  function setDevStatusFilter(status) {
    state.meshDevStatusFilter = status || "all";
    for (const b of document.querySelectorAll(".dev-status-btn")) {
      b.classList.toggle("active", (b.dataset.devStatus || "all") === state.meshDevStatusFilter);
    }
    renderDevicesTable();
  }

  function goToMeshDevice(nodeID) {
    state.meshDeviceFilter = Number(nodeID) || 0;
    state.meshPendingExitsOnly = false;
    state.deviceQuery = "";
    el("device-search-input").value = "";
    setDevStatusFilter("all");
    setPage("devices");
    renderDevicesTable();
  }

  function goToMeshSubnets(nodeID) {
    state.subnetDeviceFilter = Number(nodeID) || 0;
    state.filter = "all";
    state.query = "";
    el("search-input").value = "";
    for (const b of document.querySelectorAll(".route-filter-btn")) {
      b.classList.toggle("active", (b.dataset.filter || "all") === "all");
    }
    setPage("mesh", "routes");
    renderSubnetsTable();
  }

  function goToMeshServices(nodeID) {
    state.svcDeviceFilter = Number(nodeID) || 0;
    state.svcStatusFilter = "all";
    state.svcQuery = "";
    el("svc-search-input").value = "";
    el("svc-status-filter").value = "all";
    setPage("mesh", "services");
    syncServiceDeviceFilter();
    renderServicesTable();
  }

  function renderDevicesTable() {
    if (!state.data) return;
    const devices = state.data.devices || [];
    const subnets = state.data.subnets || [];
    const aliases = state.data.aliases || [];
    const services = state.data.services || [];

    // Pending exit banner
    const pendingExitDevices = devices.filter((d) => deviceExitInfo(d).pending.length > 0);
    const exitBanner = el("mesh-pending-exit-banner");
    if (pendingExitDevices.length > 0 && !state.meshPendingExitsOnly) {
      el("mesh-pending-exit-text").textContent = t("meshPendingExitBanner", pendingExitDevices.length);
      exitBanner.classList.remove("hidden");
    } else {
      exitBanner.classList.add("hidden");
    }

    // Pending services quick-confirm chips
    const pendingSvcs = services.filter((s) => !s.approved && s.source !== "console");
    const svcBanner = el("mesh-pending-svc-banner");
    const svcTags = el("mesh-pending-svc-tags");
    svcTags.replaceChildren();
    if (pendingSvcs.length > 0) {
      el("mesh-pending-svc-text").textContent = t("meshPendingSvcBanner", pendingSvcs.length);
      for (const svc of pendingSvcs.slice(0, 8)) {
        const chip = document.createElement("button");
        chip.type = "button";
        chip.className = "approval-chip";
        chip.title = t("meshClickConfirm");
        chip.disabled = state.pendingKeys.has(`svc:${svc.id}`);
        chip.textContent = `${svc.node_name || `#${svc.node_id}`} · ${svc.name} (${svc.proto}/${svc.port})`;
        chip.addEventListener("click", () => handleServiceAction(svc, true));
        svcTags.appendChild(chip);
      }
      if (pendingSvcs.length > 8) {
        const more = document.createElement("button");
        more.type = "button";
        more.className = "approval-chip";
        more.textContent = t("meshPendingSvcMore", pendingSvcs.length - 8);
        more.addEventListener("click", () => {
          state.svcDeviceFilter = 0;
          state.svcStatusFilter = "pending";
          el("svc-status-filter").value = "pending";
          setPage("mesh", "services");
          syncServiceDeviceFilter();
          renderServicesTable();
        });
        svcTags.appendChild(more);
      }
      svcBanner.classList.remove("hidden");
    } else {
      svcBanner.classList.add("hidden");
    }

    // Active filter banner (single-device jump or pending exits filter)
    const filterBanner = el("mesh-dev-filter-banner");
    if (state.meshDeviceFilter > 0) {
      const target = devices.find((d) => d.id === state.meshDeviceFilter);
      el("mesh-dev-filter-text").textContent = t("meshDeviceFilterBanner", target ? (target.name || `#${target.id}`) : `#${state.meshDeviceFilter}`);
      filterBanner.classList.remove("hidden");
    } else if (state.meshPendingExitsOnly) {
      el("mesh-dev-filter-text").textContent = t("meshPendingExitFilter");
      filterBanner.classList.remove("hidden");
    } else {
      filterBanner.classList.add("hidden");
    }

    // Precompute per-device subnet/service counts & pending indicators
    const subnetStats = new Map();
    for (const r of subnets) {
      const st = subnetStats.get(r.node_id) || { count: 0, pending: 0 };
      st.count++;
      if (r.status === "pending") st.pending++;
      subnetStats.set(r.node_id, st);
    }
    for (const a of aliases) {
      if (a.status === "pending") {
        const st = subnetStats.get(a.node_id) || { count: 0, pending: 0 };
        st.pending++;
        subnetStats.set(a.node_id, st);
      }
    }
    const svcStats = new Map();
    for (const s of services) {
      const st = svcStats.get(s.node_id) || { count: 0, pending: 0 };
      st.count++;
      if (!s.approved && s.source !== "console") st.pending++;
      svcStats.set(s.node_id, st);
    }

    const q = state.deviceQuery.trim().toLowerCase();
    const list = devices.filter((d) => {
      if (state.meshDeviceFilter > 0 && d.id !== state.meshDeviceFilter) return false;
      if (state.meshPendingExitsOnly && deviceExitInfo(d).pending.length === 0) return false;
      if (state.meshDevStatusFilter === "online" && (d.disabled || !d.approved || !d.online)) return false;
      if (state.meshDevStatusFilter === "pending" && (d.disabled || d.approved)) return false;
      if (state.meshDevStatusFilter === "disabled" && !d.disabled) return false;
      if (!q) return true;
      return [d.name, d.host_name, d.overlay, d.os, d.derp_home, ...(d.tags || [])]
        .filter(Boolean)
        .some((v) => String(v).toLowerCase().includes(q));
    });

    const tbody = el("devices-tbody");
    const empty = el("devices-empty");
    tbody.replaceChildren();
    if (list.length === 0) {
      empty.textContent = t("devicesEmpty");
      empty.classList.remove("hidden");
      return;
    }
    empty.classList.add("hidden");

    const tunnelsLoaded = !!(state.tunnelsData && state.tunnelsData.supported);
    const tunnelCounts = new Map();
    if (tunnelsLoaded) {
      for (const tn of (state.tunnelsData.tunnels || [])) {
        tunnelCounts.set(tn.node_id, (tunnelCounts.get(tn.node_id) || 0) + 1);
      }
    }

    for (const d of list) {
      const tr = document.createElement("tr");
      const busy = state.pendingKeys.has(`dev:${d.id}`);
      const exitInfo = deviceExitInfo(d);
      const product = { desktop: "Desktop", mobile: "Mobile", cli: "CLI", openwrt: "OpenWrt", agent: "Agent" }[d.client_type];
      const versionMissing = !d.app_version && !d.core_version;

      // 1. Name + inline rename + exit badge + hostname sub-line
      const tdDev = document.createElement("td");
      const devCell = document.createElement("div");
      devCell.className = "device-cell";
      const titleRow = document.createElement("div");
      titleRow.className = "device-title-row";
      const nameSpan = document.createElement("span");
      nameSpan.className = "device-name";
      nameSpan.textContent = d.name || `#${d.id}`;
      titleRow.appendChild(nameSpan);
      titleRow.appendChild(makeIconBtn(
        "M11.3 2.5a1.5 1.5 0 0 1 2.2 2.2L5.6 12.6 2.5 13.5l.9-3.1 7.9-7.9Z",
        t("renameAction"),
        () => handleRenameDevice(d)
      ));
      if (exitInfo.isApproved) {
        titleRow.appendChild(makeBadge(t("exitBadge"), "badge-approved"));
      } else if (exitInfo.pending.length > 0) {
        titleRow.appendChild(makeBadge(t("exitBadge"), "badge-pending"));
      }
      devCell.append(titleRow);
      if (d.host_name && d.host_name !== d.name) {
        const meta = document.createElement("div");
        meta.className = "device-meta";
        meta.textContent = d.host_name;
        devCell.appendChild(meta);
      }
      tdDev.appendChild(devCell);

      // 2. Status (single mutually-exclusive badge)
      const tdStatus = document.createElement("td");
      tdStatus.appendChild(makeDeviceStatusBadge(d));

      // 3. Mesh info (status dot + Overlay IP + relay home, aligned with platform)
      const tdMesh = document.createElement("td");
      const meshCell = document.createElement("div");
      meshCell.className = "device-mesh-cell";
      const meshRow = document.createElement("div");
      meshRow.className = "mesh-status-row";
      const dot = document.createElement("span");
      const meshStateClass = (d.disabled || d.mesh_disabled || !d.approved) ? "is-warn" : (d.online ? "is-online" : "is-offline");
      dot.className = `mesh-dot ${meshStateClass}`;
      dot.title = d.disabled ? t("disabled") : d.mesh_disabled ? t("meshDisabled") : !d.approved ? t("devicePending") : d.online ? t("online") : t("offline");
      meshRow.appendChild(dot);
      meshRow.appendChild(d.overlay ? makeCopyCode(d.overlay) : (() => { const sp = document.createElement("span"); sp.className = "faint"; sp.textContent = "—"; return sp; })());
      meshCell.appendChild(meshRow);
      if (d.mesh_disabled) meshCell.appendChild(makeBadge(t("meshDisabled"), "badge-pending"));
      const derpRaw = String(d.derp_home || "").trim();
      if (derpRaw && derpRaw.toLowerCase() !== "default") {
        const derpLabel = derpRaw === "self" ? t("derpSelfTag") : derpRaw;
        meshCell.appendChild(makeBadge(derpLabel, "badge-info"));
      }
      tdMesh.appendChild(meshCell);

      // 4. Tags (inline editing in column: removable chips + inline + button)
      const tdTags = document.createElement("td");
      const tagList = document.createElement("div");
      tagList.className = "tag-list";
      for (const tg of (d.tags || [])) {
        const chip = document.createElement("span");
        chip.className = "tag-chip";
        chip.appendChild(document.createTextNode(tagShortLabel(tg)));
        const rmBtn = document.createElement("button");
        rmBtn.type = "button";
        rmBtn.className = "tag-chip-close";
        rmBtn.disabled = busy;
        rmBtn.setAttribute("aria-label", `${t("deleteAction")} ${tg}`);
        rmBtn.textContent = "×";
        rmBtn.addEventListener("click", () => handleRemoveDeviceTag(d, tg));
        chip.appendChild(rmBtn);
        tagList.appendChild(chip);
      }
      const addTagBtn = document.createElement("button");
      addTagBtn.type = "button";
      addTagBtn.className = "tag-add-btn";
      addTagBtn.disabled = busy;
      addTagBtn.title = t("tagAddPromptTitle");
      addTagBtn.textContent = "+";
      addTagBtn.addEventListener("click", () => handleAddDeviceTag(d));
      tagList.appendChild(addTagBtn);
      tdTags.appendChild(tagList);

      // 5. Last seen (relative time)
      const tdSeen = document.createElement("td");
      tdSeen.className = "small muted";
      tdSeen.textContent = formatRelativeTime(d.last_seen);
      if (d.last_seen) tdSeen.title = new Date(d.last_seen).toLocaleString();

      // 6. Registered date
      const tdJoined = document.createElement("td");
      tdJoined.className = "small muted";
      tdJoined.textContent = formatJoinedDate(d.created_at);
      if (d.created_at) tdJoined.title = new Date(d.created_at).toLocaleString();

      // 7. Endpoint count
      const tdTunnels = document.createElement("td");
      if (!tunnelsLoaded) {
        tdTunnels.className = "faint";
        tdTunnels.textContent = "—";
      } else {
        const cnt = tunnelCounts.get(d.id) || 0;
        if (cnt > 0) {
          tdTunnels.appendChild(makeLinkAction(String(cnt), () => goToDeviceEndpoints(d.id)));
        } else {
          tdTunnels.className = "muted";
          tdTunnels.textContent = "0";
        }
      }

      // 8. App version (product + app_version, or unknown for legacy clients; OS & Core version in Details drawer)
      const tdAppVer = document.createElement("td");
      tdAppVer.className = "small";
      if (versionMissing) {
        tdAppVer.textContent = [product, t("unknownValue")].filter(Boolean).join(" · ");
        if (!product) tdAppVer.className = "small muted";
      } else {
        tdAppVer.textContent = [product, d.app_version].filter(Boolean).join(" · ") || "—";
      }

      // 9. Actions: Exit + Subnets + Services + Detail + Approve/Disable/Enable + Delete (aligned with platform)
      const tdAction = document.createElement("td");
      tdAction.className = "col-action";
      const links = document.createElement("div");
      links.className = "action-links";

      if (exitInfo.hasAny) {
        links.appendChild(makeLinkAction(
          exitInfo.pending.length > 0 ? t("exitReviewAction") : t("exitManageAction"),
          () => openExitModal(d),
          { variant: exitInfo.pending.length > 0 ? "link-action-warn" : "", disabled: busy }
        ));
      }

      const subSt = subnetStats.get(d.id);
      if (subSt && subSt.count > 0) {
        links.appendChild(makeLinkAction(
          t("devSubnetsLink", subSt.count),
          () => goToMeshSubnets(d.id),
          { dot: subSt.pending > 0 }
        ));
      }

      const svcSt = svcStats.get(d.id);
      if (svcSt && svcSt.count > 0) {
        links.appendChild(makeLinkAction(
          t("devServicesLink", svcSt.count),
          () => goToMeshServices(d.id),
          { dot: svcSt.pending > 0 }
        ));
      }

      links.appendChild(makeLinkAction(t("devDetailTitle"), () => openDeviceDetail(d)));

      for (const { action, label, warn } of deviceActions(d)) {
        links.appendChild(makeLinkAction(busy ? t("working") : t(label), () => handleDeviceAction(d, action), {
          variant: warn ? "link-action-warn" : undefined,
          disabled: busy
        }));
      }

      links.appendChild(makeLinkAction(t("deleteDeviceAction"), () => handleDeleteDevice(d), { variant: "link-action-danger", disabled: busy }));

      tdAction.appendChild(links);
      tr.append(tdDev, tdStatus, tdMesh, tdTags, tdSeen, tdJoined, tdTunnels, tdAppVer, tdAction);
      tbody.appendChild(tr);
    }
  }

  function makeDeviceStatusBadge(d) {
    if (d.disabled) return makeBadge(t("disabled"), "badge-danger");
    if (!d.approved) return makeBadge(t("devicePending"), "badge-pending");
    if (d.online) return makeBadge(t("online"), "badge-online");
    if (d.endpoint_recently_reported) return makeBadge(t("endpointRecentlyReported"), "badge-pending");
    return makeBadge(t("offline"), "badge-offline");
  }

  function deviceActions(device) {
    if (device.disabled) return [{ action: "enable", label: "enableAction" }];
    if (!device.approved) return [{ action: "approve", label: "approve" }];
    return [
      device.mesh_disabled
        ? { action: "mesh/enable", label: "meshEnableAction" }
        : { action: "mesh/disable", label: "meshDisableAction", warn: true },
      { action: "disable", label: "disableAction", warn: true }
    ];
  }

  function goToDeviceEndpoints(nodeID) {
    state.epDeviceFilter = String(nodeID);
    const sel = el("ep-device-select");
    if (sel) sel.value = String(nodeID);
    setPage("endpoints", "list");
    renderEndpoints();
  }

  function openDeviceDetail(device) {
    if (!device) return;
    state.activeDetailNodeID = device.id;
    const busy = state.pendingKeys.has(`dev:${device.id}`);
    const exitInfo = deviceExitInfo(device);
    const product = { desktop: "Desktop", mobile: "Mobile", cli: "CLI", openwrt: "OpenWrt", agent: "Agent" }[device.client_type];
    const versionMissing = !device.app_version && !device.core_version;
    const epSet = endpointSettings();
    const epBlocked = epSet.disabled_node_ids.includes(device.id);
    const tunnelsLoaded = !!(state.tunnelsData && state.tunnelsData.supported);
    const epCount = tunnelsLoaded ? (state.tunnelsData.tunnels || []).filter((tn) => tn.node_id === device.id).length : null;
    const subnets = (state.data && state.data.subnets || []).filter((s) => s.node_id === device.id);
    const services = (state.data && state.data.services || []).filter((s) => s.node_id === device.id);

    el("dev-detail-title").textContent = t("devDetailTitle");
    const head = el("dev-detail-head");
    head.replaceChildren();
    const titleSpan = document.createElement("span");
    titleSpan.className = "drawer-head-name";
    titleSpan.textContent = device.name || `#${device.id}`;
    head.appendChild(titleSpan);
    head.appendChild(makeIconBtn(
      "M11.3 2.5a1.5 1.5 0 0 1 2.2 2.2L5.6 12.6 2.5 13.5l.9-3.1 7.9-7.9Z",
      t("renameAction"),
      () => handleRenameDevice(device)
    ));

    const kv = el("dev-detail-kv");
    kv.replaceChildren();
    const addRow = (label, content) => {
      const dt = document.createElement("dt");
      dt.textContent = label;
      const dd = document.createElement("dd");
      if (typeof content === "string") dd.textContent = content;
      else dd.appendChild(content);
      kv.append(dt, dd);
    };

    addRow(t("thStatus"), makeDeviceStatusBadge(device));
    if (device.mesh_disabled) addRow(t("thDevMesh"), makeBadge(t("meshDisabled"), "badge-pending"));
    addRow(t("devDetailHostName"), device.host_name || "—");
    addRow(t("thDevOverlay"), device.overlay ? makeCopyCode(device.overlay) : "—");
    const derpRaw = String(device.derp_home || "").trim();
    const derpLabel = !derpRaw ? t("derpDefaultTag") : (derpRaw === "self" ? t("derpSelfTag") : derpRaw);
    addRow(t("thDevDerp"), makeBadge(derpLabel, derpRaw ? "badge-info" : "badge-offline"));

    if ((device.tags || []).length > 0) {
      const tl = document.createElement("div");
      tl.className = "tag-list";
      for (const tg of device.tags) {
        const chip = document.createElement("span");
        chip.className = "tag-chip";
        chip.textContent = tagShortLabel(tg);
        tl.appendChild(chip);
      }
      addRow(t("thDevTags"), tl);
    } else {
      addRow(t("thDevTags"), "—");
    }

    addRow(t("thDevOs"), formatOS(device.os) || "—");
    addRow(t("thDevAppVer"), versionMissing ? ([product, t("unknownValue")].filter(Boolean).join(" · ")) : ([product, device.app_version].filter(Boolean).join(" · ") || "—"));
    addRow(t("thDevCoreVer"), device.core_version || (versionMissing ? t("unknownValue") : "—"));

    if (epCount != null) {
      if (epCount > 0) {
        addRow(t("thDevTunnels"), makeLinkAction(String(epCount), () => { closeDeviceDetail(); goToDeviceEndpoints(device.id); }));
      } else {
        addRow(t("thDevTunnels"), "0");
      }
    } else {
      addRow(t("thDevTunnels"), "—");
    }

    const permWrap = document.createElement("div");
    permWrap.className = "device-title-row";
    permWrap.appendChild(makeBadge(epBlocked ? t("epPermBlocked") : t("epPermAllowed"), epBlocked ? "badge-danger" : "badge-approved"));
    permWrap.appendChild(makeLinkAction(
      epBlocked ? t("epPermEnableBtn") : t("epPermDisableBtn"),
      () => handleToggleDeviceEndpoints(device.id, device.name || `#${device.id}`, epBlocked),
      { variant: epBlocked ? "" : "link-action-warn" }
    ));
    addRow(t("epDetailDevicePerm"), permWrap);

    const resWrap = document.createElement("div");
    resWrap.className = "action-links";
    resWrap.appendChild(makeLinkAction(t("devSubnetsLink", subnets.length), () => { closeDeviceDetail(); goToMeshSubnets(device.id); }));
    resWrap.appendChild(makeLinkAction(t("devServicesLink", services.length), () => { closeDeviceDetail(); goToMeshServices(device.id); }));
    if (exitInfo.hasAny) {
      resWrap.appendChild(makeLinkAction(
        exitInfo.pending.length > 0 ? t("exitReviewAction") : t("exitManageAction"),
        () => openExitModal(device),
        { variant: exitInfo.pending.length > 0 ? "link-action-warn" : "" }
      ));
    }
    addRow(t("devDetailResources"), resWrap);

    addRow(t("thDevSeen"), device.last_seen ? `${formatRelativeTime(device.last_seen)} (${new Date(device.last_seen).toLocaleString()})` : "—");
    addRow(t("thDevJoined"), device.created_at ? new Date(device.created_at).toLocaleString() : "—");

    const actions = el("dev-detail-actions");
    actions.replaceChildren();
    for (const { action, label, warn } of deviceActions(device)) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = warn ? "btn btn-danger-outline" : "btn btn-primary";
      btn.disabled = busy;
      btn.textContent = busy ? t("working") : t(label);
      btn.addEventListener("click", () => handleDeviceAction(device, action));
      actions.appendChild(btn);
    }

    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn btn-danger";
    delBtn.disabled = busy;
    delBtn.textContent = t("deleteDeviceAction");
    delBtn.addEventListener("click", () => handleDeleteDevice(device));
    actions.appendChild(delBtn);

    const revokeBtn = document.createElement("button");
    revokeBtn.type = "button";
    revokeBtn.className = "btn btn-danger-outline";
    revokeBtn.disabled = busy;
    revokeBtn.textContent = t("revokeKeyAction");
    revokeBtn.addEventListener("click", () => handleDeleteDevice(device, true));
    actions.appendChild(revokeBtn);

    el("device-detail-drawer").classList.remove("hidden");
  }

  function closeDeviceDetail() {
    state.activeDetailNodeID = 0;
    el("device-detail-drawer").classList.add("hidden");
  }

  function openExitModal(device) {
    if (!device) return;
    state.activeExitNodeID = device.id;
    const devName = device.name || `#${device.id}`;
    const info = deviceExitInfo(device);
    const allExits = Array.from(new Set([...info.adv, ...info.app]));
    const busy = state.pendingKeys.has(`exit:${device.id}`);

    el("exit-modal-title").textContent = t("exitModalTitle", devName);
    const stWrap = el("exit-modal-status");
    stWrap.replaceChildren(makeBadge(
      info.isApproved ? t("statusApproved") : t("statusPending"),
      info.isApproved ? "badge-approved" : "badge-pending"
    ));
    el("exit-modal-desc").textContent = info.isApproved ? t("exitApprovedDesc") : t("exitPendingDesc");
    el("exit-modal-scope").textContent = `${t("exitScopeHint")}${allExits.length ? ` (${allExits.join(", ")})` : ""}`;

    const actions = el("exit-modal-actions");
    actions.replaceChildren();
    const cancelBtn = document.createElement("button");
    cancelBtn.type = "button";
    cancelBtn.className = "btn btn-ghost";
    cancelBtn.textContent = t("confirmCancel");
    cancelBtn.addEventListener("click", closeExitModal);
    actions.appendChild(cancelBtn);

    const actBtn = document.createElement("button");
    actBtn.type = "button";
    actBtn.disabled = busy || allExits.length === 0;
    if (info.isApproved) {
      actBtn.className = "btn btn-danger";
      actBtn.textContent = busy ? t("working") : t("revoke");
      actBtn.addEventListener("click", () => handleExitApproval(device, false));
    } else {
      actBtn.className = "btn btn-primary";
      actBtn.textContent = busy ? t("working") : t("approve");
      actBtn.addEventListener("click", () => handleExitApproval(device, true));
    }
    actions.appendChild(actBtn);
    el("exit-modal").classList.remove("hidden");
  }

  function closeExitModal() {
    state.activeExitNodeID = 0;
    el("exit-modal").classList.add("hidden");
  }

  function renderSubnetsTable() {
    if (!state.data) return;
    const subnets = state.data.subnets || [];
    const devices = state.data.devices || [];
    const usage = state.data.usage || {};

    // Alias pool usage banner
    const aliasBanner = el("subnet-alias-usage-banner");
    if (usage.alias_budget_addrs > 0) {
      const used = usage.alias_used_addrs || 0;
      const budget = usage.alias_budget_addrs;
      const rem = Math.max(budget - used, 0);
      aliasBanner.textContent = t("subnetAliasUsage", used, budget, rem);
      aliasBanner.classList.toggle("banner-warn", used >= budget);
      aliasBanner.classList.toggle("banner-info", used < budget);
      aliasBanner.classList.remove("hidden");
    } else {
      aliasBanner.classList.add("hidden");
    }

    // Device filter banner
    const devBanner = el("subnet-dev-filter-banner");
    if (state.subnetDeviceFilter > 0) {
      const target = devices.find((d) => d.id === state.subnetDeviceFilter);
      el("subnet-dev-filter-text").textContent = t("subnetDeviceFiltered", target ? (target.name || `#${target.id}`) : `#${state.subnetDeviceFilter}`);
      devBanner.classList.remove("hidden");
    } else {
      devBanner.classList.add("hidden");
    }

    const q = state.query.trim().toLowerCase();
    const filtered = subnets.filter((item) => {
      if (state.subnetDeviceFilter > 0 && item.node_id !== state.subnetDeviceFilter) return false;
      if (state.filter !== "all" && item.status !== state.filter) return false;
      if (!q) return true;
      const hostAliases = getSubnetHostAliases(item);
      return [
        item.node_name, item.host_name, item.overlay, item.route, item.alias,
        ...hostAliases.flatMap((a) => [a.host, a.alias])
      ].filter(Boolean).some((v) => String(v).toLowerCase().includes(q));
    });

    const tbody = el("subnets-tbody");
    const empty = el("subnets-empty");
    tbody.replaceChildren();
    if (filtered.length === 0) {
      empty.textContent = t("subnetsEmpty");
      empty.classList.remove("hidden");
      return;
    }
    empty.classList.add("hidden");

    for (const item of filtered) {
      const tr = document.createElement("tr");
      const hostAliases = getSubnetHostAliases(item);
      const approvedAliases = hostAliases.filter((a) => a.status === "approved" && a.alias);
      const pendingAliases = hostAliases.filter((a) => a.status === "pending");

      // 1. Subnet CIDR (copyable)
      const tdCidr = document.createElement("td");
      tdCidr.appendChild(makeCopyCode(item.route));

      // 2. Router device (dot + clickable link to Devices tab)
      const tdDev = document.createElement("td");
      const devWrap = document.createElement("div");
      devWrap.className = "status-dot-cell";
      const dot = document.createElement("i");
      dot.className = "ov-dot " + (item.online ? "tone-ok" : "tone-off");
      const devLink = document.createElement("button");
      devLink.type = "button";
      devLink.className = "link-btn";
      devLink.textContent = item.node_name || `#${item.node_id}`;
      devLink.addEventListener("click", () => goToMeshDevice(item.node_id));
      devWrap.append(dot, devLink);
      if (item.disabled) devWrap.appendChild(makeBadge(t("disabled"), "badge-danger"));
      else if (!item.node_approved) devWrap.appendChild(makeBadge(t("devicePending"), "badge-pending"));
      tdDev.appendChild(devWrap);

      // 3. Host aliases summary
      const tdAlias = document.createElement("td");
      if (approvedAliases.length === 1) {
        tdAlias.appendChild(makeCopyCode(stripHost32(approvedAliases[0].alias)));
      } else if (approvedAliases.length > 1) {
        tdAlias.appendChild(makeBadge(t("subnetHostAliasCount", approvedAliases.length), "badge-info"));
      } else if (item.alias) {
        tdAlias.appendChild(makeCopyCode(item.alias));
      } else {
        const dash = document.createElement("span");
        dash.className = "faint";
        dash.textContent = "—";
        tdAlias.appendChild(dash);
      }

      // 4. Approval status
      const tdStatus = document.createElement("td");
      tdStatus.appendChild(makeBadge(
        item.status === "approved" ? t("statusApproved") : t("statusPending"),
        item.status === "approved" ? "badge-approved" : "badge-pending"
      ));

      // 5. Actions: Manage host aliases (with pending count) + Approve/Revoke
      const tdAction = document.createElement("td");
      tdAction.className = "col-action";
      const links = document.createElement("div");
      links.className = "action-links";
      links.appendChild(makeLinkAction(
        t("subnetManageAliases"),
        () => openSubnetAliasModal(item),
        { badgeCount: pendingAliases.length }
      ));

      const key = `route:${item.node_id}:${item.route}`;
      const busy = state.pendingKeys.has(key);
      if (item.status === "approved") {
        links.appendChild(makeLinkAction(busy ? t("working") : t("revoke"), () => handleRouteAction(item, false), { variant: "link-action-danger", disabled: busy }));
      } else {
        links.appendChild(makeLinkAction(busy ? t("working") : t("approve"), () => handleRouteAction(item, true), { disabled: busy }));
      }
      tdAction.appendChild(links);

      tr.append(tdCidr, tdDev, tdAlias, tdStatus, tdAction);
      tbody.appendChild(tr);
    }
  }

  function openSubnetAliasModal(item) {
    if (!item || !state.data) return;
    state.activeSubnetAliasKey = `${item.node_id}:${item.route}`;
    el("subnet-alias-title").textContent = t("subnetAliasModalTitle", item.route);

    // Overlap check against other devices' approved non-aliased subnets
    const others = (state.data.subnets || []).filter((other) =>
      other.node_id !== item.node_id && other.status === "approved" && !other.alias && ipv4PrefixesOverlap(item.route, other.route)
    );
    const overlapAlert = el("subnet-alias-overlap-alert");
    overlapAlert.textContent = t("subnetAliasOverlap");
    overlapAlert.classList.toggle("hidden", others.length === 0);

    const unappAlert = el("subnet-alias-unapproved-alert");
    unappAlert.textContent = t("subnetAliasNeedSubnet");
    unappAlert.classList.toggle("hidden", item.status === "approved");

    el("subnet-alias-howto").textContent = t("subnetAliasHowTo");

    const legacyRow = el("subnet-alias-legacy-row");
    if (item.alias) {
      el("subnet-alias-legacy-code").textContent = item.alias;
      legacyRow.classList.remove("hidden");
    } else {
      legacyRow.classList.add("hidden");
    }

    const hostAliases = getSubnetHostAliases(item);
    const tbody = el("subnet-alias-tbody");
    const empty = el("subnet-alias-empty");
    tbody.replaceChildren();
    if (hostAliases.length === 0) {
      empty.textContent = t("subnetAliasEmpty");
      empty.classList.remove("hidden");
    } else {
      empty.classList.add("hidden");
      for (const a of hostAliases) {
        const tr = document.createElement("tr");
        const tdTarget = document.createElement("td");
        const tgtCode = document.createElement("span");
        tgtCode.className = "cidr-code";
        tgtCode.textContent = stripHost32(a.host);
        tdTarget.appendChild(tgtCode);

        const tdAlias = document.createElement("td");
        if (a.status === "approved" && a.alias) {
          tdAlias.appendChild(makeCopyCode(stripHost32(a.alias)));
        } else if (a.status === "pending") {
          tdAlias.appendChild(makeBadge(t("subnetAliasPending"), "badge-pending"));
        } else {
          const sp = document.createElement("span");
          sp.className = "faint";
          sp.textContent = t("subnetAliasUnassigned");
          tdAlias.appendChild(sp);
        }

        const tdAct = document.createElement("td");
        tdAct.className = "col-action";
        const links = document.createElement("div");
        links.className = "action-links";
        const busy = state.pendingKeys.has(`alias:${a.node_id}:${a.host}`);
        if (a.status === "approved") {
          links.appendChild(makeLinkAction(busy ? t("working") : t("revoke"), () => handleAliasAction(a, false), { variant: "link-action-danger", disabled: busy }));
        } else {
          links.appendChild(makeLinkAction(busy ? t("working") : t("approve"), () => handleAliasAction(a, true), { disabled: busy || !a.subnet_approved }));
        }
        tdAct.appendChild(links);

        tr.append(tdTarget, tdAlias, tdAct);
        tbody.appendChild(tr);
      }
    }
    el("subnet-alias-modal").classList.remove("hidden");
  }

  function closeSubnetAliasModal() {
    state.activeSubnetAliasKey = "";
    el("subnet-alias-modal").classList.add("hidden");
  }

  function syncServiceDeviceFilter() {
    const sel = el("svc-device-filter");
    sel.replaceChildren();
    const allOpt = document.createElement("option");
    allOpt.value = "0";
    allOpt.textContent = t("svcDeviceAll");
    sel.appendChild(allOpt);
    const devices = ((state.data && state.data.devices) || []).slice().sort((a, b) => (a.name || "").localeCompare(b.name || ""));
    for (const d of devices) {
      const opt = document.createElement("option");
      opt.value = String(d.id);
      opt.textContent = d.name || `#${d.id}`;
      sel.appendChild(opt);
    }
    if (state.svcDeviceFilter > 0 && devices.some((d) => d.id === state.svcDeviceFilter)) {
      sel.value = String(state.svcDeviceFilter);
    } else {
      state.svcDeviceFilter = 0;
      sel.value = "0";
    }
  }

  function syncServiceNodeSelect() {
    const sel = el("svc-node-select");
    const prev = sel.value;
    sel.replaceChildren();
    const devices = (state.data && state.data.devices) || [];
    for (const d of devices) {
      const opt = document.createElement("option");
      opt.value = String(d.id);
      opt.textContent = `${d.name || `#${d.id}`}${d.overlay ? ` (${d.overlay})` : ""}`;
      sel.appendChild(opt);
    }
    if (prev && devices.some((d) => String(d.id) === prev)) sel.value = prev;
    el("svc-create-btn").disabled = devices.length === 0;
    el("svc-open-modal-btn").disabled = devices.length === 0;
  }

  function openSvcCreateModal() {
    syncServiceNodeSelect();
    if (state.svcDeviceFilter > 0) {
      const sel = el("svc-node-select");
      if (Array.from(sel.options).some((o) => o.value === String(state.svcDeviceFilter))) {
        sel.value = String(state.svcDeviceFilter);
      }
    }
    el("svc-create-modal").classList.remove("hidden");
    el("svc-name-input").focus();
  }

  function closeSvcCreateModal() {
    el("svc-create-modal").classList.add("hidden");
  }

  function renderServicesTable() {
    if (!state.data) return;
    const all = state.data.services || [];
    const q = state.svcQuery.trim().toLowerCase();
    const list = all.filter((svc) => {
      if (state.svcDeviceFilter > 0 && svc.node_id !== state.svcDeviceFilter) return false;
      if (state.svcStatusFilter === "pending" && (svc.approved || svc.source === "console")) return false;
      if (state.svcStatusFilter === "confirmed" && !svc.approved) return false;
      if (state.svcStatusFilter === "console" && svc.source !== "console") return false;
      if (!q) return true;
      return [svc.name, svc.node_name, svc.overlay, svc.target, svc.note, svc.proto, String(svc.port)]
        .filter(Boolean)
        .some((v) => String(v).toLowerCase().includes(q));
    });

    const tbody = el("services-tbody");
    const empty = el("services-empty");
    tbody.replaceChildren();
    if (list.length === 0) {
      empty.textContent = all.length === 0 ? t("servicesEmpty") : t("svcNoMatch");
      empty.classList.remove("hidden");
      return;
    }
    empty.classList.add("hidden");

    for (const svc of list) {
      const tr = document.createElement("tr");

      // 1. Owning device (clickable + disabled/pending badges)
      const tdDev = document.createElement("td");
      const devWrap = document.createElement("div");
      devWrap.className = "status-dot-cell";
      const dot = document.createElement("i");
      dot.className = "ov-dot " + (svc.node_online ? "tone-ok" : "tone-off");
      const devLink = document.createElement("button");
      devLink.type = "button";
      devLink.className = "link-btn";
      devLink.textContent = svc.node_name || `#${svc.node_id}`;
      devLink.addEventListener("click", () => goToMeshDevice(svc.node_id));
      devWrap.append(dot, devLink);
      if (svc.node_disabled) devWrap.appendChild(makeBadge(t("svcDeviceDisabled"), "badge-danger"));
      else if (svc.node_approved === false) devWrap.appendChild(makeBadge(t("svcDevicePending"), "badge-pending"));
      tdDev.appendChild(devWrap);

      // 2. Service name + copyable svc:<name>
      const tdName = document.createElement("td");
      const nameCell = document.createElement("div");
      nameCell.className = "device-cell";
      const nameDiv = document.createElement("div");
      nameDiv.className = "device-name";
      nameDiv.textContent = svc.name;
      nameCell.append(nameDiv, makeCopyCode(`svc:${svc.name}`));
      tdName.appendChild(nameCell);

      // 3. Mesh access address (<overlay>:<port> copyable + proto badge)
      const tdAddr = document.createElement("td");
      const addrWrap = document.createElement("div");
      addrWrap.className = "addr-cell";
      const meshAddr = svc.overlay ? `${svc.overlay}:${svc.port}` : `:${svc.port}`;
      addrWrap.append(makeCopyCode(meshAddr), makeTypeBadge(svc.proto));
      tdAddr.appendChild(addrWrap);

      // 4. Local target
      const tdTarget = document.createElement("td");
      tdTarget.className = "cidr-code";
      tdTarget.textContent = svc.target || `127.0.0.1:${svc.port}`;

      // 5. Reachability (4-state with tooltips)
      const tdReach = document.createElement("td");
      let reachBadge;
      if (!svc.health_checked) {
        reachBadge = makeBadge("—", "badge-offline");
        reachBadge.title = t("svcReachUnknownTip");
      } else if (svc.target_ok && svc.mesh_ok) {
        reachBadge = makeBadge(t("svcReachOk"), "badge-online");
        reachBadge.title = t("svcReachOkTip");
      } else if (svc.target_ok && !svc.mesh_ok) {
        reachBadge = makeBadge(t("svcReachLoopback"), "badge-pending");
        reachBadge.title = isLoopbackTarget(svc.target || "") ? t("svcReachLoopbackTip") : t("svcReachRemoteTip", svc.target);
      } else {
        reachBadge = makeBadge(t("svcReachDown"), "badge-danger");
        reachBadge.title = t("svcReachDownTip");
      }
      tdReach.appendChild(reachBadge);

      // 6. Status + Admin badge
      const tdStatus = document.createElement("td");
      const stRow = document.createElement("div");
      stRow.className = "device-title-row";
      stRow.appendChild(makeBadge(
        svc.approved ? t("statusConfirmed") : t("statusUnconfirmed"),
        svc.approved ? "badge-approved" : "badge-pending"
      ));
      if (svc.source === "console") {
        stRow.appendChild(makeBadge(t("svcSourceConsole"), "badge-info"));
      }
      tdStatus.appendChild(stRow);

      // 7. Note
      const tdNote = document.createElement("td");
      tdNote.className = "svc-note-cell small muted";
      tdNote.textContent = svc.note || "—";
      if (svc.note) tdNote.title = svc.note;

      // 8. Actions
      const tdAction = document.createElement("td");
      tdAction.className = "col-action";
      const links = document.createElement("div");
      links.className = "action-links";
      const busy = state.pendingKeys.has(`svc:${svc.id}`);
      if (svc.source === "console") {
        links.appendChild(makeLinkAction(busy ? t("working") : t("deleteAction"), () => handleDeleteService(svc), { variant: "link-action-danger", disabled: busy }));
      } else if (!svc.approved) {
        links.appendChild(makeLinkAction(busy ? t("working") : t("confirmAction"), () => handleServiceAction(svc, true), { disabled: busy }));
      } else {
        links.appendChild(makeLinkAction(busy ? t("working") : t("svcParkAction"), () => handleServiceAction(svc, false), { variant: "link-action-warn", disabled: busy }));
      }
      tdAction.appendChild(links);

      tr.append(tdDev, tdName, tdAddr, tdTarget, tdReach, tdStatus, tdNote, tdAction);
      tbody.appendChild(tr);
    }
  }

  function renderInvitesTable() {
    const tbody = el("invites-tbody");
    const empty = el("invites-empty");
    tbody.replaceChildren();
    el("invite-create-btn").disabled = !state.data.invites_supported;
    if (!state.data.invites_supported) {
      empty.textContent = t("invitesUnsupported");
      empty.classList.remove("hidden");
      return;
    }
    const list = state.data.invites || [];
    if (list.length === 0) {
      empty.textContent = t("invitesEmpty");
      empty.classList.remove("hidden");
      return;
    }
    empty.classList.add("hidden");

    for (const inv of list) {
      const tr = document.createElement("tr");
      const tdKey = document.createElement("td");
      const prefix = document.createElement("div");
      prefix.className = "cidr-code";
      prefix.textContent = `${inv.prefix}…`;
      const meta = document.createElement("div");
      meta.className = "muted small";
      meta.textContent = [inv.note, (inv.tags || []).join(" ")].filter(Boolean).join(" · ") || `#${inv.id}`;
      tdKey.append(prefix, meta);
      tr.appendChild(tdKey);

      const tdUses = document.createElement("td");
      tdUses.textContent = inv.max_uses === 0 ? t("usesUnlimited", inv.uses) : t("usesLimited", inv.uses, inv.max_uses);
      tr.appendChild(tdUses);

      const tdExp = document.createElement("td");
      tdExp.className = "small";
      tdExp.textContent = inv.expires_at_ms ? new Date(inv.expires_at_ms).toLocaleString() : t("neverExpires");
      tr.appendChild(tdExp);

      const tdState = document.createElement("td");
      const stateMap = {
        usable: [t("invStateUsable"), "badge-approved"],
        used_up: [t("invStateUsedUp"), "badge-offline"],
        expired: [t("invStateExpired"), "badge-offline"],
        revoked: [t("invStateRevoked"), "badge-danger"]
      };
      const [label, cls] = stateMap[inv.state] || [inv.state, "badge-offline"];
      tdState.appendChild(makeBadge(label, cls));
      tr.appendChild(tdState);

      const tdAction = document.createElement("td");
      tdAction.className = "col-action";
      if (inv.state === "usable") {
        const busy = state.pendingKeys.has(`inv:${inv.id}`);
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn btn-danger-outline btn-sm";
        btn.disabled = busy;
        btn.textContent = busy ? t("working") : t("revoke");
        btn.addEventListener("click", () => handleRevokeInvite(inv));
        tdAction.appendChild(btn);
      }
      tr.appendChild(tdAction);
      tbody.appendChild(tr);
    }
  }

  // ===== Mesh › Network overview ===========================================
  // Same blocks and rules as web/console pages/mesh/NetworkOverview.tsx: a
  // stat strip, "needs attention" (subnets whose every router is offline,
  // services that fail on the mesh address) and every approved, enabled device
  // — full cards for those offering a subnet / service / exit, compact tiles
  // for the rest. Pending approvals are not repeated here: the persistent
  // right rail already lists them on every page.

  const MO_TILE_LIMIT = 30;
  const MO_COPY_D = "M5.5 5.5V3.2A1.2 1.2 0 0 1 6.7 2h6.1A1.2 1.2 0 0 1 14 3.2v6.1a1.2 1.2 0 0 1-1.2 1.2h-2.3M3.2 5.5h6.1A1.2 1.2 0 0 1 10.5 6.7v6.1A1.2 1.2 0 0 1 9.3 14H3.2A1.2 1.2 0 0 1 2 12.8V6.7a1.2 1.2 0 0 1 1.2-1.2Z";
  // Client product icons (stroke drawings matching the platform's choice of
  // monitor / phone / window / router; anything else is "not reported").
  const MO_TYPE_ICONS = {
    desktop: [["rect", { x: 2, y: 4, width: 20, height: 13, rx: 2 }], ["path", { d: "M8 21h8M12 17v4" }]],
    mobile: [["rect", { x: 7, y: 2, width: 10, height: 20, rx: 2 }], ["path", { d: "M11 18h2" }]],
    cli: [["rect", { x: 3, y: 3, width: 18, height: 18, rx: 2 }], ["path", { d: "M3 9h18M9 21V9" }]],
    openwrt: [["rect", { x: 3, y: 13, width: 18, height: 8, rx: 2 }], ["path", { d: "M7 17h.01M11 17h.01M8 13 6 6M16 13l2-7" }]],
    unknown: [["circle", { cx: 12, cy: 12, r: 10 }], ["path", { d: "M9.1 9a3 3 0 0 1 5.8 1c0 2-3 3-3 3M12 17h.01" }]]
  };
  const moState = { query: "", onlineOnly: false, showAll: false, bound: false };

  function moActive(d) { return d.approved && !d.disabled && !d.mesh_disabled; }
  function moIsExit(d) { return deviceExitInfo(d).app.length > 0; }
  function moSubnets(d) {
    return ((state.data && state.data.subnets) || []).filter((r) => r.node_id === d.id && r.status === "approved" && !r.is_exit);
  }
  function moServices(d) {
    return ((state.data && state.data.services) || []).filter((s) => s.node_id === d.id && (s.approved || s.source === "console"));
  }
  function moSvcState(s) {
    if (!s.health_checked) return null;
    if (s.target_ok && s.mesh_ok) return "ok";
    return s.target_ok ? "loopback" : "down";
  }

  function moTypeIcon(type) {
    const kind = Object.prototype.hasOwnProperty.call(MO_TYPE_ICONS, type) && type !== "unknown" ? type : "unknown";
    const label = { desktop: t("moTypeDesktop"), mobile: t("moTypeMobile"), cli: t("moTypeCli"), openwrt: "OpenWrt", unknown: t("moTypeUnknown") }[kind];
    const wrap = document.createElement("span");
    wrap.className = "mo-type";
    wrap.dataset.clientType = kind;
    wrap.title = label;
    wrap.setAttribute("role", "img");
    wrap.setAttribute("aria-label", label);
    const svg = svgEl("svg", { viewBox: "0 0 24 24", fill: "none", stroke: "currentColor", "stroke-width": "1.8", "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" });
    for (const [tag, attrs] of MO_TYPE_ICONS[kind]) svg.appendChild(svgEl(tag, attrs));
    wrap.appendChild(svg);
    return wrap;
  }

  function moDot(online) {
    const dot = document.createElement("i");
    dot.className = "mo-dot" + (online ? " on" : "");
    return dot;
  }

  function moCopyText(text, cls) {
    const wrap = document.createElement("span");
    wrap.className = "mo-copy " + (cls || "");
    const span = document.createElement("span");
    span.textContent = text;
    wrap.append(span, makeIconBtn(MO_COPY_D, t("epCopyBtn"), (e) => { e.stopPropagation(); copyText(text, span); }));
    return wrap;
  }

  function moNameLink(d) {
    const a = document.createElement("button");
    a.type = "button";
    a.className = "mo-name";
    a.textContent = d.name || `#${d.id}`;
    a.title = d.name || "";
    a.addEventListener("click", () => openDeviceDetail(d));
    return a;
  }

  function moDeviceCard(d) {
    const card = document.createElement("div");
    card.className = "mo-card" + (d.online ? "" : " off");
    const head = document.createElement("div");
    head.className = "mo-card-head";
    const title = document.createElement("div");
    title.className = "mo-card-title";
    title.append(moDot(d.online), moTypeIcon(d.client_type), moNameLink(d), moCopyText(d.overlay, "mo-ip"));
    if (moIsExit(d)) title.appendChild(makeBadge(t("moExit"), "badge-info"));
    head.appendChild(title);
    if ((d.tags || []).length) {
      const who = document.createElement("span");
      who.className = "mo-who";
      who.textContent = d.tags.join(" ");
      head.appendChild(who);
    }
    const body = document.createElement("div");
    body.className = "mo-card-body";
    if (!d.online) {
      const note = document.createElement("div");
      note.className = "mo-label";
      note.textContent = t("moOfflineNote");
      body.appendChild(note);
    }
    const subnets = moSubnets(d);
    if (subnets.length) {
      const sec = document.createElement("div");
      const lbl = document.createElement("div");
      lbl.className = "mo-label";
      lbl.textContent = t("moSubnets");
      sec.appendChild(lbl);
      for (const r of subnets) {
        const row = document.createElement("div");
        row.className = "mo-line";
        row.appendChild(makeCopyCode(stripHost32(r.route)));
        if (r.alias) {
          const al = document.createElement("span");
          al.className = "mo-label";
          al.textContent = `${t("moAlias")} ${stripHost32(r.alias)}`;
          row.appendChild(al);
        }
        sec.appendChild(row);
      }
      body.appendChild(sec);
    }
    const services = moServices(d);
    if (services.length) {
      const sec = document.createElement("div");
      const lbl = document.createElement("div");
      lbl.className = "mo-label";
      lbl.textContent = t("moServices");
      sec.appendChild(lbl);
      for (const s of services) {
        const row = document.createElement("div");
        row.className = "mo-line";
        const name = document.createElement("strong");
        name.textContent = s.name;
        row.append(name, moCopyText(`${d.overlay}:${s.port}`, "mo-ip"), makeBadge(String(s.proto || "tcp"), "badge-offline"));
        const st = moSvcState(s);
        if (st === "ok") row.appendChild(makeBadge(t("moReachOk"), "badge-approved"));
        if (st === "loopback") row.appendChild(makeBadge(t("moReachLoopback"), "badge-pending"));
        if (st === "down") row.appendChild(makeBadge(t("moReachDown"), "badge-danger"));
        sec.appendChild(row);
      }
      body.appendChild(sec);
    }
    card.append(head, body);
    return card;
  }

  function moDeviceTile(d) {
    const tile = document.createElement("div");
    tile.className = "mo-tile" + (d.online ? "" : " off");
    const name = document.createElement("div");
    name.className = "mo-tile-name";
    name.append(moDot(d.online), moTypeIcon(d.client_type), moNameLink(d));
    const meta = document.createElement("div");
    meta.className = "mo-tile-meta";
    meta.appendChild(moCopyText(d.overlay, "mo-ip"));
    const who = document.createElement("span");
    who.className = "mo-who";
    who.textContent = (d.tags || []).join(" ");
    who.title = who.textContent;
    meta.appendChild(who);
    tile.append(name, meta);
    return tile;
  }

  function bindMeshOverview() {
    if (moState.bound) return;
    moState.bound = true;
    el("mo-search").addEventListener("input", (e) => { moState.query = e.target.value || ""; renderMeshOverview(); });
    el("mo-online-only").addEventListener("change", (e) => { moState.onlineOnly = !!e.target.checked; renderMeshOverview(); });
    el("mo-show-all").addEventListener("click", () => { moState.showAll = true; renderMeshOverview(); });
  }

  function renderMeshOverview() {
    if (!state.data) return;
    bindMeshOverview();
    const devices = state.data.devices || [];
    const live = devices.filter(moActive);
    const online = live.filter((d) => d.online).length;

    // Stat strip. Seats only when this server sets a cap (self-hosted usually
    // has none, and "x / unlimited" says nothing).
    const usage = state.data.usage || {};
    const stats = [
      [t("moStatOnline"), `${online} / ${devices.length}`, () => { state.meshDeviceFilter = 0; state.meshPendingExitsOnly = false; setDevStatusFilter("online"); setPage("devices"); renderDevicesTable(); }],
      ...(usage.seats_limit > 0 ? [[t("moStatSeats"), `${usage.seats_used || 0} / ${usage.seats_limit}`, () => goToMeshDevice(0)]] : []),
      [t("moStatSubnets"), String(live.reduce((a, d) => a + moSubnets(d).length, 0)), () => goToMeshSubnets(0)],
      [t("moStatServices"), String(live.reduce((a, d) => a + moServices(d).length, 0)), () => goToMeshServices(0)],
      [t("moStatExits"), String(live.filter(moIsExit).length), () => goToMeshDevice(0)]
    ];
    const strip = el("mo-stats");
    strip.replaceChildren();
    for (const [label, value, go] of stats) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "mo-stat";
      const l = document.createElement("div");
      l.className = "mo-stat-label";
      l.textContent = label;
      const v = document.createElement("div");
      v.className = "mo-stat-value";
      v.textContent = value;
      b.append(l, v);
      b.addEventListener("click", go);
      strip.appendChild(b);
    }

    // Needs attention: a subnet is unreachable when every active router for
    // it is offline; a confirmed service on an online device that fails its
    // health check on the mesh address.
    const routers = new Map();
    for (const d of live) for (const r of moSubnets(d)) routers.set(r.route, [...(routers.get(r.route) || []), d]);
    const dead = [...routers.entries()].filter(([, ds]) => ds.every((d) => !d.online));
    const bad = live.filter((d) => d.online).flatMap((d) => moServices(d)
      .filter((s) => { const st = moSvcState(s); return st === "loopback" || st === "down"; })
      .map((s) => ({ d, s })));
    const attn = el("mo-attn");
    const list = el("mo-attn-list");
    list.replaceChildren();
    el("mo-attn-title").textContent = t("moAttention");
    const issue = (title, ...rest) => {
      const row = document.createElement("div");
      row.className = "mo-issue";
      const h = document.createElement("div");
      h.className = "mo-issue-title";
      h.textContent = title;
      const p = document.createElement("div");
      p.className = "mo-issue-text";
      p.append(...rest);
      row.append(h, p);
      list.appendChild(row);
    };
    const link = (text, go) => {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "mo-link";
      b.textContent = text;
      b.addEventListener("click", go);
      return b;
    };
    const sep = state.lang === "zh" ? "、" : ", ";
    for (const [route, ds] of dead) {
      const code = document.createElement("span");
      code.className = "cidr-code";
      code.textContent = stripHost32(route);
      const parts = [code, document.createTextNode(" " + t("moDeadSubnetVia"))];
      ds.forEach((d, i) => { if (i) parts.push(document.createTextNode(sep)); parts.push(link(d.name || `#${d.id}`, () => goToMeshSubnets(d.id))); });
      issue(t("moDeadSubnetTitle"), ...parts);
    }
    for (const { d, s } of bad) {
      issue(t("moBadServiceTitle"),
        link(`${d.name || `#${d.id}`} / ${s.name}`, () => goToMeshServices(d.id)),
        document.createTextNode(moSvcState(s) === "loopback" ? t("moBadLoopback") : t("moBadDown")));
    }
    attn.classList.toggle("hidden", dead.length + bad.length === 0);

    // What's on the network.
    el("mo-whats-here").textContent = t("moWhatsHere");
    el("mo-online-only-label").textContent = t("moOnlineOnly");
    el("mo-search").placeholder = t("moSearch");
    const q = moState.query.trim().toLowerCase();
    const match = (d) => (!moState.onlineOnly || d.online) && (!q ||
      [d.name, d.host_name, d.overlay, ...(d.tags || []), ...moSubnets(d).map((r) => r.route), ...moServices(d).map((s) => s.name)]
        .filter(Boolean).join(" ").toLowerCase().includes(q));
    const order = (a, b) => Number(b.online) - Number(a.online) || String(a.name).localeCompare(String(b.name));
    const offers = (d) => moSubnets(d).length > 0 || moServices(d).length > 0 || moIsExit(d);
    const cards = live.filter(offers).sort(order).filter(match);
    const tiles = live.filter((d) => !offers(d)).sort(order).filter(match);
    const matched = el("mo-matched");
    matched.textContent = t("moMatched", cards.length + tiles.length);
    matched.classList.toggle("hidden", !(q || moState.onlineOnly));

    const empty = el("mo-empty");
    const well = el("mo-well");
    const emptyText = devices.length === 0 ? t("moNoDevices") : live.length === 0 ? t("moNoActive") : cards.length + tiles.length === 0 ? t("moNoMatch") : "";
    empty.textContent = emptyText;
    empty.classList.toggle("hidden", !emptyText);
    well.classList.toggle("hidden", !!emptyText);
    if (emptyText) return;

    el("mo-offering-title").textContent = t("moOffering", cards.length);
    el("mo-offering-title").classList.toggle("hidden", cards.length === 0);
    el("mo-cards").replaceChildren(...cards.map(moDeviceCard));
    el("mo-cards").classList.toggle("hidden", cards.length === 0);
    el("mo-others-title").textContent = cards.length ? t("moOthers", tiles.length) : t("moAllDevices", tiles.length);
    el("mo-others-title").classList.toggle("hidden", tiles.length === 0);
    el("mo-others-title").classList.toggle("is-first", cards.length === 0);
    const shown = moState.showAll || q ? tiles : tiles.slice(0, MO_TILE_LIMIT);
    el("mo-tiles").replaceChildren(...shown.map(moDeviceTile));
    el("mo-tiles").classList.toggle("hidden", tiles.length === 0);
    const more = el("mo-show-all");
    more.textContent = t("moShowAll", tiles.length);
    more.classList.toggle("hidden", shown.length >= tiles.length);
  }

  function renderDashboard() {
    if (!state.data) return;
    updateNavAndTabBadges();
    const banner = el("policy-banner");
    banner.textContent = state.data.settings && state.data.settings.auto_approve_routes
      ? t("policyAutoSubnets")
      : t("policyManual");
    banner.classList.remove("hidden");
    renderDevicesTable();
    renderMeshOverview();
    renderSubnetsTable();
    syncServiceDeviceFilter();
    syncServiceNodeSelect();
    renderServicesTable();
    renderInvitesTable();

    // Refresh open Mesh modals & device detail drawer cleanly after background reload
    if (state.activeDetailNodeID > 0 && !el("device-detail-drawer").classList.contains("hidden")) {
      const dev = (state.data.devices || []).find((d) => d.id === state.activeDetailNodeID);
      if (dev) openDeviceDetail(dev);
      else closeDeviceDetail();
    }
    if (state.activeExitNodeID > 0 && !el("exit-modal").classList.contains("hidden")) {
      const dev = (state.data.devices || []).find((d) => d.id === state.activeExitNodeID);
      if (dev && deviceExitInfo(dev).hasAny) openExitModal(dev);
      else closeExitModal();
    }
    if (state.activeSubnetAliasKey && !el("subnet-alias-modal").classList.contains("hidden")) {
      const sub = (state.data.subnets || []).find((s) => `${s.node_id}:${s.route}` === state.activeSubnetAliasKey);
      if (sub) openSubnetAliasModal(sub);
      else closeSubnetAliasModal();
    }
  }

  function formatBytes(n) {
    if (!Number.isFinite(n) || n <= 0) return "0 B";
    const units = ["B", "KB", "MB", "GB", "TB"];
    let i = 0;
    let v = n;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
  }

  // ===== Mutations ==========================================================
  async function handleToggleDeviceEndpoints(nodeID, devName, enable) {
    const key = `epdev:${nodeID}`;
    state.pendingKeys.add(key);
    renderEndpointSettings();
    try {
      const updated = await apiFetch(enable ? "/api/tunnels/device/enable" : "/api/tunnels/device/disable", {
        method: "POST",
        body: JSON.stringify({ node_id: nodeID })
      });
      if (state.tunnelsData) state.tunnelsData.settings = updated;
      showToast(t("toastEpDevPermUpdated", devName), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      renderEndpoints();
      renderEndpointSettings();
      if (state.data) renderDevicesTable();
      if (state.activeDetailNodeID > 0 && state.data && !el("device-detail-drawer").classList.contains("hidden")) {
        const dev = (state.data.devices || []).find((d) => d.id === state.activeDetailNodeID);
        if (dev) openDeviceDetail(dev);
      }
      renderRightRail();
    }
  }

  async function handleDeleteEndpoint(ep) {
    const devName = ep.node_name || `#${ep.node_id}`;
    const ok = await openConfirm({
      title: t("confirmDeleteEpTitle"),
      body: t("confirmDeleteEpBody", ep.name, devName),
      impacts: [
        `${ep.name} (${String(ep.type || "").toUpperCase()})`,
        ep.public_addr ? `${ep.public_addr} → ${ep.local_addr || "—"}` : (ep.local_addr || "—")
      ],
      okLabel: t("epCleanBtn"),
      okClass: "btn-danger"
    });
    if (!ok) return;
    const key = `ep:${ep.node_id}:${ep.name}`;
    state.pendingKeys.add(key);
    renderEndpoints();
    try {
      await apiFetch("/api/tunnels/delete", {
        method: "POST",
        body: JSON.stringify({ node_id: ep.node_id, name: ep.name })
      });
      showToast(t("toastEpDeleted", ep.name), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadTunnels();
    }
  }

  async function handlePurgeOfflineEndpoints() {
    const all = (state.tunnelsData && state.tunnelsData.tunnels) || [];
    const offlineCount = all.filter((x) => !(x.status === "online" && x.node_online)).length;
    if (offlineCount === 0) return;
    const ok = await openConfirm({
      title: t("confirmPurgeOfflineTitle"),
      body: t("confirmPurgeOfflineBody", offlineCount),
      impacts: [],
      okLabel: t("epCleanBtn"),
      okClass: "btn-danger"
    });
    if (!ok) return;
    const btn = el("ep-purge-offline-btn");
    btn.disabled = true;
    try {
      const res = await apiFetch("/api/tunnels/purge-offline", { method: "POST", body: "{}" });
      showToast(t("toastEpPurged", res.removed || 0), "ok");
      await loadTunnels();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      renderEndpoints();
    }
  }

  async function handleAliasAction(item, approve) {
    const devName = item.node_name || `#${item.node_id}`;
    if (!approve) {
      const ok = await openConfirm({
        title: t("confirmRevokeHostAliasTitle"),
        body: t("confirmRevokeHostAliasBody", stripHost32(item.host)),
        impacts: [t("impactDevice", devName, item.overlay), item.alias ? `${stripHost32(item.host)} ↔ ${stripHost32(item.alias)}` : stripHost32(item.host)],
        okLabel: t("revoke"),
        okClass: "btn-danger"
      });
      if (!ok) return;
    }
    const key = `alias:${item.node_id}:${item.host}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch(approve ? "/api/aliases/approve" : "/api/aliases/revoke", {
        method: "POST",
        body: JSON.stringify({ node_id: item.node_id, host: item.host })
      });
      showToast(t("toastAliasUpdated", devName, stripHost32(item.host)), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  async function handleExitApproval(device, approve) {
    const devName = device.name || `#${device.id}`;
    const info = deviceExitInfo(device);
    const routes = approve
      ? (info.adv.length > 0 ? info.adv : info.app)
      : (info.app.length > 0 ? info.app : info.adv);
    if (routes.length === 0) return;
    if (!approve) {
      const ok = await openConfirm({
        title: t("exitRevokeTitle", devName),
        body: t("exitRevokeDesc"),
        impacts: [t("impactDevice", devName, device.overlay), ...routes.map((r) => t("impactRoute", r))],
        okLabel: t("revoke"),
        okClass: "btn-danger"
      });
      if (!ok) return;
    }
    const key = `exit:${device.id}`;
    state.pendingKeys.add(key);
    openExitModal(device);
    try {
      for (const route of routes) {
        await apiFetch(approve ? "/api/routes/approve" : "/api/routes/revoke", {
          method: "POST",
          body: JSON.stringify({ node_id: device.id, route })
        });
      }
      showToast(approve ? t("toastExitApproved", devName) : t("toastExitRevoked", devName), "ok");
      closeExitModal();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  async function handleRenameDevice(device) {
    const devName = device.name || `#${device.id}`;
    const nextName = await openPrompt({
      title: t("renameDeviceTitle"),
      body: t("renameDeviceBody", devName),
      label: t("renameDeviceLabel"),
      value: device.name || "",
      placeholder: "openwrt-office"
    });
    if (nextName === null || !nextName.trim() || nextName.trim() === device.name) return;
    const key = `dev:${device.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch("/api/devices/rename", { method: "POST", body: JSON.stringify({ node_id: device.id, name: nextName.trim() }) });
      showToast(t("toastDeviceUpdated", nextName.trim()), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadAllPrimary();
    }
  }

  async function handleAddDeviceTag(device) {
    const devName = device.name || `#${device.id}`;
    const raw = await openPrompt({
      title: t("tagAddPromptTitle"),
      body: t("tagAddPromptBody", devName),
      label: t("tagAddPromptLabel"),
      value: "",
      placeholder: "router"
    });
    if (raw === null) return;
    const added = raw.split(",").map(toTagSelector).filter(Boolean);
    if (added.length === 0) return;
    const next = Array.from(new Set([...(device.tags || []), ...added]));
    const key = `dev:${device.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch("/api/devices/tags", { method: "POST", body: JSON.stringify({ node_id: device.id, tags: next }) });
      showToast(t("toastDeviceUpdated", devName), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  async function handleRemoveDeviceTag(device, tag) {
    const devName = device.name || `#${device.id}`;
    const next = (device.tags || []).filter((x) => x !== tag);
    const key = `dev:${device.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch("/api/devices/tags", { method: "POST", body: JSON.stringify({ node_id: device.id, tags: next }) });
      showToast(t("toastDeviceUpdated", devName), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  // revoke: the device is lost or not trusted; its key never joins again.
  async function handleDeleteDevice(device, revoke = false) {
    const devName = device.name || `#${device.id}`;
    const impacts = [t("impactDevice", devName, device.overlay)];
    for (const r of (device.approved_routes || [])) impacts.push(t("impactRoute", r));
    for (const s of (device.service_names || [])) impacts.push(t("impactService", s));
    const ok = await openConfirm({
      title: t(revoke ? "confirmRevokeKeyTitle" : "confirmDeleteDeviceTitle"),
      body: t(revoke ? "confirmRevokeKeyBody" : "confirmDeleteDeviceBody", devName),
      impacts,
      check: revoke ? null : { label: t("deleteReleaseLabel"), desc: t("deleteReleaseDesc") },
      okLabel: t(revoke ? "revokeKeyAction" : "deleteDeviceAction"),
      okClass: "btn-danger"
    });
    if (!ok) return;
    const req = { node_id: device.id };
    if (revoke) req.revoke_key = true;
    else if (confirmChecked()) req.release_names = true;
    const key = `dev:${device.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch("/api/devices/delete", { method: "POST", body: JSON.stringify(req) });
      showToast(t(revoke ? "toastKeyRevoked" : "toastDeviceDeleted", devName), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadAllPrimary();
    }
  }

  async function handleDeleteService(svc) {
    const devName = svc.node_name || `#${svc.node_id}`;
    const ok = await openConfirm({
      title: t("confirmDeleteServiceTitle"),
      body: t("confirmDeleteServiceBody", devName, svc.name),
      impacts: [t("impactDevice", devName, svc.overlay), t("impactService", `${svc.name} (${svc.proto}/${svc.port})`)],
      okLabel: t("deleteAction"),
      okClass: "btn-danger"
    });
    if (!ok) return;
    const key = `svc:${svc.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch("/api/services/delete", { method: "POST", body: JSON.stringify({ service_id: svc.id }) });
      showToast(t("toastServiceDeleted", svc.name), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  async function handleRouteAction(item, approve) {
    const devName = item.node_name || `#${item.node_id}`;
    if (!approve) {
      const ok = await openConfirm({
        title: item.is_exit ? t("confirmRevokeExitTitle") : t("confirmRevokeSubnetTitle"),
        body: item.is_exit ? t("confirmRevokeExitBody", devName, item.route) : t("confirmRevokeSubnetBody", devName, item.route),
        impacts: [t("impactDevice", devName, item.overlay), t("impactRoute", item.route)],
        okLabel: t("revoke"),
        okClass: "btn-danger"
      });
      if (!ok) return;
    } else if (item.is_exit) {
      const ok = await openConfirm({
        title: t("confirmApproveExitTitle"),
        body: t("confirmApproveExitBody", devName, item.route),
        impacts: [t("impactDevice", devName, item.overlay), t("impactRoute", item.route)],
        okLabel: t("approve"),
        okClass: "btn-primary"
      });
      if (!ok) return;
    }

    const key = `route:${item.node_id}:${item.route}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch(approve ? "/api/routes/approve" : "/api/routes/revoke", {
        method: "POST",
        body: JSON.stringify({ node_id: item.node_id, route: item.route })
      });
      showToast(approve ? t("toastApproved", devName, item.route) : t("toastRevoked", devName, item.route), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  async function handleDeviceAction(device, action) {
    const devName = device.name || `#${device.id}`;
    const confirmation = {
      "mesh/disable": ["confirmDisableMeshTitle", "confirmDisableMeshBody", "meshDisableAction"],
      disable: ["confirmDisableDeviceTitle", "confirmDisableDeviceBody", "disableAction"],
      unapprove: ["confirmUnapproveDeviceTitle", "confirmUnapproveDeviceBody", "unapproveDevice"]
    }[action];
    if (confirmation) {
      const [title, body, label] = confirmation;
      const impacts = [t("impactDevice", devName, device.overlay)];
      for (const r of (device.approved_routes || [])) impacts.push(t("impactRoute", r));
      for (const s of (device.service_names || [])) impacts.push(t("impactService", s));
      const ok = await openConfirm({
        title: t(title),
        body: t(body, devName),
        impacts,
        okLabel: t(label),
        okClass: "btn-danger"
      });
      if (!ok) return;
    }

    const key = `dev:${device.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch(`/api/devices/${action}`, { method: "POST", body: JSON.stringify({ node_id: device.id }) });
      showToast(t("toastDeviceUpdated", devName), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadAllPrimary();
    }
  }

  async function handleServiceAction(svc, approve) {
    const devName = svc.node_name || `#${svc.node_id}`;
    if (!approve) {
      const ok = await openConfirm({
        title: t("confirmUnconfirmServiceTitle"),
        body: t("confirmUnconfirmServiceBody", devName, svc.name),
        impacts: [t("impactDevice", devName, svc.overlay), t("impactService", `${svc.name} (${svc.proto}/${svc.port})`)],
        okLabel: t("svcParkAction"),
        okClass: "btn-danger"
      });
      if (!ok) return;
    }

    const key = `svc:${svc.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch(approve ? "/api/services/approve" : "/api/services/unapprove", {
        method: "POST",
        body: JSON.stringify({ service_id: svc.id })
      });
      showToast(t("toastServiceUpdated", svc.name), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  async function handleRevokeInvite(inv) {
    const ok = await openConfirm({
      title: t("confirmRevokeInviteTitle"),
      body: t("confirmRevokeInviteBody", inv.prefix),
      impacts: inv.note ? [`#${inv.id} · ${inv.note}`] : [`#${inv.id} · ${inv.prefix}…`],
      okLabel: t("revoke"),
      okClass: "btn-danger"
    });
    if (!ok) return;

    const key = `inv:${inv.id}`;
    state.pendingKeys.add(key);
    renderDashboard();
    try {
      await apiFetch("/api/invites/revoke", { method: "POST", body: JSON.stringify({ key_id: inv.id }) });
      showToast(t("toastInviteRevoked", inv.id), "ok");
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      state.pendingKeys.delete(key);
      await loadOverview();
    }
  }

  // ===== Clipboard helpers ==================================================
  function copyTextLegacy(text) {
    const ta = document.createElement("textarea");
    ta.className = "sr-copy-buffer";
    ta.setAttribute("readonly", "");
    ta.value = text;
    document.body.appendChild(ta);
    ta.focus({ preventScroll: true });
    ta.select();
    ta.setSelectionRange(0, text.length);
    let ok = false;
    try { ok = document.execCommand("copy"); } catch { ok = false; }
    ta.remove();
    return ok;
  }

  function selectElementText(node) {
    if (!node || !window.getSelection) return false;
    try {
      const range = document.createRange();
      range.selectNodeContents(node);
      const sel = window.getSelection();
      sel.removeAllRanges();
      sel.addRange(range);
      return true;
    } catch { return false; }
  }

  async function copyText(text, sourceEl) {
    if (!text) return;
    if (window.isSecureContext && navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      try {
        await navigator.clipboard.writeText(text);
        showToast(t("copied"), "ok");
        return;
      } catch {}
    }
    if (copyTextLegacy(text)) { showToast(t("copied"), "ok"); return; }
    if (selectElementText(sourceEl)) { showToast(t("copyManualHint"), "error"); return; }
    showToast(t("errGeneric"), "error");
  }

  // ===== Event Listeners ====================================================
  const toggleLang = () => setLanguage(state.lang === "zh" ? "en" : "zh");
  el("auth-lang-toggle").addEventListener("click", toggleLang);
  el("auth-theme-toggle").addEventListener("click", cycleTheme);

  // User menu popover (bottom of sidebar, matching platform console)
  el("user-menu-trigger").addEventListener("click", (e) => {
    e.stopPropagation();
    toggleUserMenu();
  });
  el("um-account").addEventListener("click", () => {
    closeUserMenu();
    setPage("account");
  });
  for (const [wrapId, trigId] of [["um-theme-wrap", "um-theme-trigger"], ["um-lang-wrap", "um-lang-trigger"]]) {
    el(trigId).addEventListener("click", (e) => {
      e.stopPropagation();
      const wrap = el(wrapId);
      const willOpen = !wrap.classList.contains("is-open");
      for (const [otherW, otherT] of [["um-theme-wrap", "um-theme-trigger"], ["um-lang-wrap", "um-lang-trigger"]]) {
        el(otherW).classList.toggle("is-open", otherW === wrapId && willOpen);
        el(otherT).setAttribute("aria-expanded", otherW === wrapId && willOpen ? "true" : "false");
      }
    });
  }
  for (const btn of document.querySelectorAll("[data-theme-choice]")) {
    btn.addEventListener("click", () => {
      setThemeMode(btn.dataset.themeChoice);
      closeUserMenu();
    });
  }
  for (const btn of document.querySelectorAll("[data-lang-choice]")) {
    btn.addEventListener("click", () => {
      setLanguage(btn.dataset.langChoice);
      closeUserMenu();
    });
  }
  document.addEventListener("click", (e) => {
    if (!el("user-menu-popover").classList.contains("hidden") && !el("user-menu-wrap").contains(e.target)) {
      closeUserMenu();
    }
  });

  if (window.matchMedia) {
    window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => {
      if (state.theme === "system") applyTheme();
    });
  }

  el("collapse-side-btn").addEventListener("click", () => {
    state.sideCollapsed = !state.sideCollapsed;
    localStorage.setItem("calabi_manager_side_collapsed", state.sideCollapsed ? "1" : "0");
    applySidebarState();
  });
  el("mobile-menu-btn").addEventListener("click", () => {
    el("calabi-side").classList.toggle("is-mobile-open");
    el("side-backdrop").classList.toggle("is-open");
  });
  el("side-backdrop").addEventListener("click", closeMobileSidebar);

  for (const btn of document.querySelectorAll(".side-item[data-page]")) {
    btn.addEventListener("click", () => setPage(btn.dataset.page || "mesh"));
  }
  for (const btn of document.querySelectorAll(".mesh-subtab[data-meshtab]")) {
    btn.addEventListener("click", () => setMeshTab(btn.dataset.meshtab || "overview"));
  }
  for (const btn of document.querySelectorAll(".ep-subtab[data-eptab]")) {
    btn.addEventListener("click", () => setEpTab(btn.dataset.eptab || "list"));
  }

  // Right rail & shortcut links
  el("mesh-devices-shortcut").addEventListener("click", () => setPage("devices"));
  el("devices-invite-shortcut").addEventListener("click", () => setPage("invites"));
  el("rail-devices-card").addEventListener("click", () => {
    state.meshDeviceFilter = 0;
    state.meshPendingExitsOnly = false;
    setDevStatusFilter("all");
    setPage("devices");
  });
  el("rail-endpoints-card").addEventListener("click", () => setPage("endpoints", "list"));

  // Endpoints filters, purge, settings & modals
  for (const btn of document.querySelectorAll(".ep-status-btn")) {
    btn.addEventListener("click", () => {
      state.epStatusFilter = btn.dataset.epStatus || "all";
      for (const b of document.querySelectorAll(".ep-status-btn")) b.classList.toggle("active", b === btn);
      renderEndpoints();
    });
  }
  el("ep-type-select").addEventListener("change", (e) => { state.epTypeFilter = e.target.value || "all"; renderEndpoints(); });
  el("ep-device-select").addEventListener("change", (e) => { state.epDeviceFilter = e.target.value || "all"; renderEndpoints(); });
  el("ep-search-input").addEventListener("input", (e) => { state.epQuery = e.target.value || ""; renderEndpoints(); });
  el("nm-enforce-btn").addEventListener("click", handleEnforceNames);
  el("nm-confirm-all-btn").addEventListener("click", () => decideName({ action: "confirm-all" }, t("nmConfirmedToast")));
  el("ep-purge-offline-btn").addEventListener("click", handlePurgeOfflineEndpoints);
  el("ep-guide-btn").addEventListener("click", () => el("endpoint-guide-modal").classList.remove("hidden"));
  el("ep-guide-close").addEventListener("click", () => el("endpoint-guide-modal").classList.add("hidden"));
  el("endpoint-guide-modal").addEventListener("click", (e) => {
    if (e.target === el("endpoint-guide-modal")) el("endpoint-guide-modal").classList.add("hidden");
  });
  el("endpoint-detail-modal").addEventListener("click", (e) => {
    if (e.target === el("endpoint-detail-modal")) el("endpoint-detail-modal").classList.add("hidden");
  });
  el("dev-detail-close").addEventListener("click", closeDeviceDetail);
  el("device-detail-drawer").addEventListener("click", (e) => {
    if (e.target === el("device-detail-drawer")) closeDeviceDetail();
  });

  el("ep-settings-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const btn = el("ep-settings-save-btn");
    btn.disabled = true;
    try {
      const cur = endpointSettings();
      const maxVal = Number(el("ep-setting-max-input").value || 0);
      const updated = await apiFetch("/api/tunnels/settings", {
        method: "PUT",
        body: JSON.stringify({
          enabled: el("ep-setting-enabled").checked,
          disabled_node_ids: cur.disabled_node_ids,
          max_tunnels_per_node: Number.isFinite(maxVal) && maxVal >= 0 ? Math.min(Math.trunc(maxVal), 256) : 0
        })
      });
      if (state.tunnelsData) state.tunnelsData.settings = updated;
      showToast(t("toastEpSettingsSaved"), "ok");
      renderEndpoints();
      renderEndpointSettings();
      if (state.data) renderDevicesTable();
      if (state.activeDetailNodeID > 0 && state.data && !el("device-detail-drawer").classList.contains("hidden")) {
        const dev = (state.data.devices || []).find((d) => d.id === state.activeDetailNodeID);
        if (dev) openDeviceDetail(dev);
      }
      renderRightRail();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      btn.disabled = false;
    }
  });

  el("recheck-init-btn").addEventListener("click", () => bootstrap());
  el("refresh-btn").addEventListener("click", () => loadAllPrimary());

  el("login-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const errBox = el("login-error");
    errBox.classList.add("hidden");
    const submitBtn = el("login-submit");
    submitBtn.disabled = true;
    submitBtn.textContent = t("signingIn");
    try {
      const res = await apiFetch("/api/auth/login", {
        method: "POST",
        body: JSON.stringify({
          username: el("login-username").value.trim(),
          password: el("login-password").value
        })
      });
      setUserDisplay(res.username);
      state.csrfToken = res.csrf_token || "";
      state.meshnetID = res.meshnet_id || state.meshnetID;
      el("login-password").value = "";
      setView("dashboard");
      await loadAllPrimary();
    } catch (err) {
      errBox.textContent = formatApiError(err);
      errBox.classList.remove("hidden");
    } finally {
      submitBtn.disabled = false;
      submitBtn.textContent = t("signIn");
    }
  });

  el("logout-btn").addEventListener("click", async () => {
    closeUserMenu();
    try { await apiFetch("/api/auth/logout", { method: "POST" }); } catch {}
    state.csrfToken = "";
    state.data = null;
    state.tunnelsData = null;
    state.trafficData = null;
    clearInviteSecret();
    setView("login");
  });

  el("invite-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const payload = { note: el("invite-note").value.trim() };
    const usesVal = el("invite-uses").value;
    if (usesVal === "reusable") payload.reusable = true;
    else payload.max_uses = Number(usesVal);

    const expVal = el("invite-expiry").value;
    if (expVal === "never") payload.no_expiry = true;
    else payload.expires_in_seconds = Number(expVal);

    const tagsRaw = el("invite-tags").value.trim();
    if (tagsRaw) payload.tags = tagsRaw.split(",").map((s) => s.trim()).filter(Boolean);

    const btn = el("invite-create-btn");
    btn.disabled = true;
    try {
      const res = await apiFetch("/api/invites", { method: "POST", body: JSON.stringify(payload) });
      el("invite-key-code").textContent = res.key || "";
      if (res.qr_data_url && res.qr_data_url.startsWith("data:image/png;base64,")) {
        const img = el("invite-qr-img");
        img.src = res.qr_data_url;
        img.alt = t("inviteQrAlt");
        el("invite-qr-wrap").classList.remove("hidden");
      } else {
        el("invite-qr-img").removeAttribute("src");
        el("invite-qr-wrap").classList.add("hidden");
      }
      if (res.invite_url) {
        el("invite-url-code").textContent = res.invite_url;
        el("invite-url-row").classList.remove("hidden");
      } else el("invite-url-row").classList.add("hidden");
      if (res.join_cmd) {
        el("invite-cmd-code").textContent = res.join_cmd;
        el("invite-cmd-row").classList.remove("hidden");
      } else el("invite-cmd-row").classList.add("hidden");
      el("invite-secret-box").classList.remove("hidden");
      el("invite-note").value = "";
      await loadOverview();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      btn.disabled = false;
    }
  });

  el("copy-invite-url-btn").addEventListener("click", () => copyText(el("invite-url-code").textContent, el("invite-url-code")));
  el("copy-invite-cmd-btn").addEventListener("click", () => copyText(el("invite-cmd-code").textContent, el("invite-cmd-code")));
  el("copy-invite-key-btn").addEventListener("click", () => copyText(el("invite-key-code").textContent, el("invite-key-code")));

  el("settings-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const btn = el("settings-save-btn");
    btn.disabled = true;
    try {
      const budget = Number(el("setting-alias-budget").value || 0);
      await apiFetch("/api/settings", {
        method: "PUT",
        body: JSON.stringify({
          require_device_approval: el("setting-require-device").checked,
          auto_approve_routes: el("setting-auto-subnets").checked,
          alias_addr_budget: Number.isFinite(budget) && budget >= 0 ? Math.trunc(budget) : 0
        })
      });
      showToast(t("toastSettingsSaved"), "ok");
      await loadOverview();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      btn.disabled = false;
    }
  });

  el("svc-open-modal-btn").addEventListener("click", openSvcCreateModal);
  el("svc-modal-cancel").addEventListener("click", closeSvcCreateModal);
  el("svc-create-modal").addEventListener("click", (e) => { if (e.target === el("svc-create-modal")) closeSvcCreateModal(); });
  el("svc-search-input").addEventListener("input", (e) => { state.svcQuery = e.target.value || ""; renderServicesTable(); });
  el("svc-device-filter").addEventListener("change", (e) => { state.svcDeviceFilter = Number(e.target.value) || 0; renderServicesTable(); });
  el("svc-status-filter").addEventListener("change", (e) => { state.svcStatusFilter = e.target.value || "all"; renderServicesTable(); });

  el("svc-create-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const target = el("svc-target-input").value.trim();
    if (!isLoopbackTarget(target)) {
      showToast(t("svcTargetLoopbackErr"), "error");
      el("svc-target-input").focus();
      return;
    }
    const btn = el("svc-create-btn");
    btn.disabled = true;
    try {
      const payload = {
        node_id: Number(el("svc-node-select").value),
        name: el("svc-name-input").value.trim(),
        proto: el("svc-proto-select").value,
        port: Number(el("svc-port-input").value),
        target,
        note: el("svc-note-input").value.trim()
      };
      await apiFetch("/api/services/create", { method: "POST", body: JSON.stringify(payload) });
      showToast(t("toastServiceCreated", payload.name), "ok");
      el("svc-name-input").value = "";
      el("svc-port-input").value = "";
      el("svc-target-input").value = "";
      el("svc-note-input").value = "";
      closeSvcCreateModal();
      await loadOverview();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      btn.disabled = false;
    }
  });

  el("revoke-other-sessions-btn").addEventListener("click", async () => {
    const btn = el("revoke-other-sessions-btn");
    btn.disabled = true;
    try {
      const res = await apiFetch("/api/auth/sessions/revoke-others", { method: "POST" });
      showToast(t("toastSessionsRevoked", res.revoked || 0), "ok");
      await loadOverview();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      btn.disabled = false;
    }
  });

  el("change-password-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const btn = el("pw-save-btn");
    btn.disabled = true;
    try {
      const res = await apiFetch("/api/auth/password", {
        method: "POST",
        body: JSON.stringify({
          current_password: el("pw-current-input").value,
          new_password: el("pw-new-input").value
        })
      });
      if (res.csrf_token) state.csrfToken = res.csrf_token;
      el("pw-current-input").value = "";
      el("pw-new-input").value = "";
      showToast(t("toastPasswordChanged"), "ok");
      await loadOverview();
    } catch (err) {
      if (err.status === 401) { handleUnauthorized(); return; }
      showToast(formatApiError(err), "error");
    } finally {
      btn.disabled = false;
    }
  });

  for (const btn of document.querySelectorAll(".dev-status-btn")) {
    btn.addEventListener("click", () => setDevStatusFilter(btn.dataset.devStatus || "all"));
  }
  el("mesh-filter-pending-exits-btn").addEventListener("click", () => {
    state.meshDeviceFilter = 0;
    state.meshPendingExitsOnly = true;
    setDevStatusFilter("all");
    renderDevicesTable();
  });
  el("mesh-dev-clear-filter-btn").addEventListener("click", () => {
    state.meshDeviceFilter = 0;
    state.meshPendingExitsOnly = false;
    renderDevicesTable();
  });
  el("subnet-clear-dev-btn").addEventListener("click", () => {
    state.subnetDeviceFilter = 0;
    renderSubnetsTable();
  });
  el("exit-modal").addEventListener("click", (e) => { if (e.target === el("exit-modal")) closeExitModal(); });
  el("subnet-alias-close").addEventListener("click", closeSubnetAliasModal);
  el("subnet-alias-modal").addEventListener("click", (e) => { if (e.target === el("subnet-alias-modal")) closeSubnetAliasModal(); });

  for (const btn of document.querySelectorAll(".route-filter-btn")) {
    btn.addEventListener("click", () => {
      state.filter = btn.dataset.filter || "all";
      for (const b of document.querySelectorAll(".route-filter-btn")) b.classList.toggle("active", b === btn);
      renderSubnetsTable();
    });
  }

  el("search-input").addEventListener("input", (e) => { state.query = e.target.value || ""; renderSubnetsTable(); });
  el("device-search-input").addEventListener("input", (e) => { state.deviceQuery = e.target.value || ""; renderDevicesTable(); });

  el("confirm-cancel").addEventListener("click", () => closeConfirm(false));
  el("confirm-ok").addEventListener("click", () => closeConfirm(true));
  el("confirm-modal").addEventListener("click", (e) => { if (e.target === el("confirm-modal")) closeConfirm(false); });
  el("prompt-cancel").addEventListener("click", () => closePrompt(null));
  el("prompt-form").addEventListener("submit", (e) => { e.preventDefault(); closePrompt(el("prompt-input").value); });
  el("prompt-modal").addEventListener("click", (e) => { if (e.target === el("prompt-modal")) closePrompt(null); });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      if (!el("user-menu-popover").classList.contains("hidden")) closeUserMenu();
      if (!el("confirm-modal").classList.contains("hidden")) closeConfirm(false);
      if (!el("prompt-modal").classList.contains("hidden")) closePrompt(null);
      if (!el("exit-modal").classList.contains("hidden")) closeExitModal();
      if (!el("subnet-alias-modal").classList.contains("hidden")) closeSubnetAliasModal();
      if (!el("svc-create-modal").classList.contains("hidden")) closeSvcCreateModal();
      if (!el("endpoint-guide-modal").classList.contains("hidden")) el("endpoint-guide-modal").classList.add("hidden");
      if (!el("endpoint-detail-modal").classList.contains("hidden")) el("endpoint-detail-modal").classList.add("hidden");
      if (!el("device-detail-drawer").classList.contains("hidden")) closeDeviceDetail();
    }
  });

  applySidebarState();
  applyStaticCopy();
  bootstrap();
})();
