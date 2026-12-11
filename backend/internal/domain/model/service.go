package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/team/llmgateway/internal/domain/billing"
	"github.com/team/llmgateway/internal/pkg/resp"
)

// APIError 是带 HTTP 状态码与业务码的领域错误，handler 据此返回响应。
type APIError struct {
	HTTPStatus int
	Code       int
	Message    string
}

func (e *APIError) Error() string { return e.Message }

func errBadRequest(msg string) *APIError {
	return &APIError{HTTPStatus: http.StatusBadRequest, Code: resp.CodeBadRequest, Message: msg}
}
func errConflict(msg string) *APIError {
	return &APIError{HTTPStatus: http.StatusConflict, Code: resp.CodeConflict, Message: msg}
}
func errNotFound(msg string) *APIError {
	return &APIError{HTTPStatus: http.StatusNotFound, Code: resp.CodeNotFound, Message: msg}
}
func errInternal() *APIError {
	return &APIError{HTTPStatus: http.StatusInternalServerError, Code: resp.CodeInternalError, Message: "服务器内部错误"}
}

// PriceRef 是 models.dev 参考价按 billing.cny_rate 折算后的人民币倍率（人民币 / 百万 token）。
type PriceRef struct {
	Input     float64
	Output    float64
	CacheRead float64
	UpdatedAt time.Time
}

// PriceSource 供价格参考接口查询 models.dev 缓存价格（由装配层以 sync.Syncer 适配）。
type PriceSource interface {
	ReferencePrice(externalName string) (PriceRef, bool)
	// ResolveCatalog 解析一次目录命中：provider/modelID 非空时取该条目，
	// 否则按对外模型名推荐条目。返回人民币折算价 + 美元原始价 + 来源。
	ResolveCatalog(provider, modelID, externalName string) (CatalogPrice, bool)
	// SearchPrices 按关键词（模型 ID/供应商）搜索价格目录，返回美元/百万 token 原始价。
	SearchPrices(q string) []CatalogEntry
	// LastUpdated 返回最近一次成功同步价格的时间；从未同步返回零值。
	LastUpdated() time.Time
}

// PriceView 是四段价视图（人民币/百万 token；CacheWrite 0 = 该段未启用）。
type PriceView struct {
	Input      float64 `json:"Input"`
	Output     float64 `json:"Output"`
	CacheRead  float64 `json:"CacheRead"`
	CacheWrite float64 `json:"CacheWrite"`
}

// CatalogSourceInfo 是命中的 models.dev 条目来源（美元原始价，供前端展示）。
type CatalogSourceInfo struct {
	Provider     string  `json:"Provider"`
	ModelID      string  `json:"ModelID"`
	InputUSD     float64 `json:"InputUSD"`
	OutputUSD    float64 `json:"OutputUSD"`
	CacheReadUSD float64 `json:"CacheReadUSD"`
}

// CatalogPrice 是一次目录命中的完整信息。
type CatalogPrice struct {
	Source    CatalogSourceInfo
	Prices    PriceView // 人民币/百万 token（CacheWrite 缺省 0）
	UpdatedAt time.Time
}

// CatalogApplyResult 是 ApplyCatalog 的预览/应用结果。
//   - DryRun=true 时只返回 Before/After 与 Changed，不落库（默认行为）；
//   - Mode 表示当前生效口径：v2（sale_v2 已存在且可解析）或 legacy（旧三段）。
type CatalogApplyResult struct {
	DryRun    bool              `json:"DryRun"`
	Mode      string            `json:"Mode"`
	Source    CatalogSourceInfo `json:"Source"`
	Before    PriceView         `json:"Before"`
	After     PriceView         `json:"After"`
	Changed   bool              `json:"Changed"`
	UpdatedAt string            `json:"UpdatedAt"`
}

// CatalogEntry 价格目录条目（供应商维度），供搜索浏览 models.dev 参考价使用。
// 三段口径下只保留 input/output/cache_read（models.dev 的 cache_write/reasoning 价无对应计费段，忽略）。
type CatalogEntry struct {
	Provider  string  `json:"Provider"`
	ModelID   string  `json:"ModelID"`
	InputUSD  float64 `json:"InputUSD"` // 美元 / 百万 token
	OutputUSD float64 `json:"OutputUSD"`
	CacheUSD  float64 `json:"CacheReadUSD"`
}

// ExternalModelInput 创建/更新对外模型的可写字段。
type ExternalModelInput struct {
	ExternalName string
	Description  string
	Enabled      *bool
	SaleRates    billing.Rates
	TimeConfig   *billing.TimeCoeffConfig
	ContextTiers []billing.TierRule
	// Aliases 为仅用于模型名解析的别名（不出现在 /v1/models）；空为无别名。
	Aliases []string
	// MagpieModel 为代理侧模型名；nil/空串 = 未映射（不转发）。写入前会 trim 并归一空串为 nil。
	MagpieModel *string
	// BoundInternalRef 绑定到哪个内部模型（网关 ref，如 group/x 或 provider/model）。
	// nil = 不修改（更新时保留原值）；指向空串 = 解绑。
	BoundInternalRef *string
}

// normalizeBound：trim；空串归一为 nil（未绑定只有一种表示）。
func normalizeBound(v *string) *string {
	if v == nil {
		return nil
	}
	t := strings.TrimSpace(*v)
	if t == "" {
		return nil
	}
	return &t
}

// Service 承载对外模型 CRUD 与价格应用业务逻辑。
type Service struct {
	store  *Store
	pricer PriceSource
	// autoNameExists 跨表重名校验：判断某名称是否已被 auto_models.name 占用
	// （经 SetAutoNameChecker 由装配层注入；nil=跳过该检查）。
	autoNameExists func(ctx context.Context, name string) (bool, error)
	// nameWriteHook 对外模型名/启用态写入后的跨包失效钩子（经 SetNameWriteHook 注入，nil=跳过）。
	// automodel.ResolveMembers 的结果 JOIN 了 external_models 的 external_name/enabled，
	// 故本包任一写路径成功后需回调其读缓存失效（P1-4）。
	nameWriteHook func()
}

// NewService 创建对外模型服务。
func NewService(store *Store) *Service {
	return &Service{store: store}
}

// SetNameWriteHook 注入对外模型写路径后的失效钩子（装配层传入，用于失效 automodel 的跨包读缓存）。
func (s *Service) SetNameWriteHook(fn func()) { s.nameWriteHook = fn }

// notifyNameWrite 在写路径成功后回调失效钩子（nil 时跳过）。
func (s *Service) notifyNameWrite() {
	if s.nameWriteHook != nil {
		s.nameWriteHook()
	}
}

// SetPriceSource 注入 models.dev 价格源（价格参考/应用售价接口使用）。
func (s *Service) SetPriceSource(p PriceSource) { s.pricer = p }

// SetAutoNameChecker 注入「是否与 Auto 模型重名」的校验（装配层传入，查 auto_models）。
func (s *Service) SetAutoNameChecker(fn func(ctx context.Context, name string) (bool, error)) {
	s.autoNameExists = fn
}

// checkAutoName 跨表重名校验（对外模型名不得与任意 Auto 名冲突）；未注入检查器时跳过。
func (s *Service) checkAutoName(ctx context.Context, name string) error {
	if s.autoNameExists == nil {
		return nil
	}
	exists, err := s.autoNameExists(ctx, name)
	if err != nil {
		return fmt.Errorf("check auto name: %w", err)
	}
	if exists {
		return errConflict("模型名已被 Auto 模型占用")
	}
	return nil
}

// normalizeAliases 去空白、去重并保持顺序；出现空白项返回 400（非空校验）。
func normalizeAliases(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		a := strings.TrimSpace(raw)
		if a == "" {
			return nil, errBadRequest("别名不能为空")
		}
		if seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out, nil
}

// validateAliases 归一化别名并校验命名空间（扁平）：不得与本模型 external_name 相同、
// 不得与任何其他 external_name 重复、不得与任何其他模型的别名重复、不得与任何 Auto 名重复。
// selfID 为当前模型主键（创建传 0，更新传自身 ID），用于排除对自身 external_name/别名的误判。
// 冲突返回明确错误。
func (s *Service) validateAliases(ctx context.Context, raw []string, selfName string, selfID int64) ([]string, error) {
	aliases, err := normalizeAliases(raw)
	if err != nil {
		return nil, err
	}
	for _, a := range aliases {
		if a == selfName {
			return nil, errBadRequest("别名不能与模型对外名称相同")
		}
		other, err := s.store.GetByName(ctx, a)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("check alias name: %w", err)
		}
		if err == nil && other.ID != selfID {
			return nil, errConflict("别名已被其他对外模型占用")
		}
		// 别名↔别名互斥：不得与他人模型的别名重复（此前仅校验 external_name，存在漏网）。
		taken, err := s.store.AliasExistsForOther(ctx, a, selfID)
		if err != nil {
			return nil, fmt.Errorf("check alias uniqueness: %w", err)
		}
		if taken {
			return nil, errConflict("别名已被其他对外模型占用")
		}
		if s.autoNameExists != nil {
			exists, err := s.autoNameExists(ctx, a)
			if err != nil {
				return nil, fmt.Errorf("check auto name for alias: %w", err)
			}
			if exists {
				return nil, errConflict("别名已被 Auto 模型占用")
			}
		}
	}
	return aliases, nil
}

// NameTaken 判断某名称是否已被任一对外模型的 external_name 或别名占用（忽略 enabled）。
// 供 automodel 侧跨表命名空间校验（Auto 名不得撞任何对外模型名或别名）。
func (s *Service) NameTaken(ctx context.Context, name string) (bool, error) {
	return s.store.NameOrAliasExists(ctx, name)
}

// GetByExternalName 返回指定对外名称的启用模型。无启用模型返回 ErrNotFound。
func (s *Service) GetByExternalName(ctx context.Context, externalName string) (*ExternalModel, error) {
	m, err := s.store.GetByExternalName(ctx, externalName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return m, nil
}

// GetByID 按主键查询对外模型（探测开销记账等场景用）。
func (s *Service) GetByID(ctx context.Context, id int64) (*ExternalModel, error) {
	return s.store.GetByID(ctx, id)
}

// GetByName 按对外名称查询（忽略 enabled）；无记录返回 sql.ErrNoRows。
// 供 Auto 模型跨表重名校验等场景使用（需检查全部对外模型名，含未启用者）。
func (s *Service) GetByName(ctx context.Context, name string) (*ExternalModel, error) {
	return s.store.GetByName(ctx, name)
}

// validateInput 校验对外模型可写字段：名称非空、售价三段（三键）非负、可选时段/分档合法。
func (s *Service) validateInput(in ExternalModelInput) error {
	if in.ExternalName == "" {
		return errBadRequest("模型对外名称不能为空")
	}
	if err := billing.ValidateRates(in.SaleRates); err != nil {
		return errBadRequest("sale_rates 非法：" + err.Error())
	}
	if in.TimeConfig != nil {
		if err := billing.ValidateTimeConfig(*in.TimeConfig); err != nil {
			return errBadRequest("time_config 非法：" + err.Error())
		}
	}
	if len(in.ContextTiers) > 0 {
		if err := billing.ValidateTiers(in.ContextTiers); err != nil {
			return errBadRequest("context_tiers 非法：" + err.Error())
		}
	}
	if err := validateMagpieModel(in.MagpieModel); err != nil {
		return err
	}
	return nil
}

// validateMagpieModel 校验代理模型名：非空时必须是紧凑标识符（不含空白/控制字符），
// 长度上限 128；不校验它是否在代理侧存在（那是代理侧的事实，灵枢不做二次真相源）。
func validateMagpieModel(p *string) error {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	if len(v) > 128 {
		return errBadRequest("magpie_model 过长（上限 128 字节）")
	}
	for _, r := range v {
		if r <= ' ' || r == 0x7f {
			return errBadRequest("magpie_model 不能包含空白或控制字符")
		}
	}
	return nil
}

// normalizeMagpieModel 归一化代理模型名：trim 后空串归一为 nil（「未映射」只有一种表示）。
func normalizeMagpieModel(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}

func normalizeEnabled(in *bool, def bool) bool {
	if in != nil {
		return *in
	}
	return def
}

// checkExternalNameAliasCollision 校验对外名不得撞「其他」模型（id != selfID）的别名：
// 扁平命名空间下 external_name 与 aliases 双向互斥。selfID=0 表示新建。
func (s *Service) checkExternalNameAliasCollision(ctx context.Context, name string, selfID int64) error {
	taken, err := s.store.AliasExistsForOther(ctx, name, selfID)
	if err != nil {
		return fmt.Errorf("check external name alias collision: %w", err)
	}
	if taken {
		return errConflict("模型外部名已被其他对外模型的别名占用")
	}
	return nil
}

// CreateModel 创建对外模型：校验 + 别名命名空间 + 名称唯一 + 跨表重名（Auto）+ 入库。
func (s *Service) CreateModel(ctx context.Context, in ExternalModelInput) (*ExternalModel, error) {
	if err := s.validateInput(in); err != nil {
		return nil, err
	}
	// 别名命名空间校验（去重/非空/不撞本模型名/不撞其他对外名/不撞 Auto 名）。
	aliases, err := s.validateAliases(ctx, in.Aliases, in.ExternalName, 0)
	if err != nil {
		return nil, err
	}
	// 名称唯一预检查（友好报错）；store 层 23505 兜底并发冲突。
	if _, err := s.store.GetByName(ctx, in.ExternalName); err == nil {
		return nil, errConflict("模型外部名已存在")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check external name: %w", err)
	}
	// 跨表重名：对外模型名不得与任意 Auto 名冲突（与 automodel 侧对称）。
	if err := s.checkAutoName(ctx, in.ExternalName); err != nil {
		return nil, err
	}
	// 反向命名空间：对外名不得撞其他模型的别名（此前仅校验别名→external_name 单向，存在漏网）。
	if err := s.checkExternalNameAliasCollision(ctx, in.ExternalName, 0); err != nil {
		return nil, err
	}

	bound := normalizeBound(in.BoundInternalRef)
	magpieModel := normalizeMagpieModel(in.MagpieModel)
	if magpieModel == nil && bound != nil {
		// 绑定到内部模型即等于「转发到该上游模型」：MagpieModel 是转发真源，
		// 不填会让调用直接报「模型尚未接入转发服务」。这里自动补齐，避免两处手填不一致。
		magpieModel = bound
	}
	created, err := s.store.Insert(ctx, &ExternalModel{
		ExternalName:     in.ExternalName,
		Description:      in.Description,
		Enabled:          normalizeEnabled(in.Enabled, true),
		SaleRates:        in.SaleRates,
		TimeConfig:       in.TimeConfig,
		ContextTiers:     in.ContextTiers,
		Aliases:          aliases,
		MagpieModel:      normalizeMagpieModel(in.MagpieModel),
		BoundInternalRef: normalizeBound(in.BoundInternalRef),
	})
	if err != nil {
		if errors.Is(err, ErrNameExists) {
			return nil, errConflict("模型外部名已存在")
		}
		if errors.Is(err, ErrMagpieModelExists) {
			return nil, errConflict("该代理模型已被其他对外模型映射")
		}
		return nil, fmt.Errorf("create external model: %w", err)
	}
	// 缓存失效：新增对外名后，GetByExternalName 的名称缓存必须立即刷新（写路径显式失效，无 TTL）。
	s.store.invalidateExternalName(created.ExternalName)
	// 别名与其规范名为不同缓存键：逐个失效，避免旧别名负缓存滞留。
	for _, a := range created.Aliases {
		s.store.invalidateExternalName(a)
	}
	// 跨包失效：通知 automodel 失效其 ResolveMembers 缓存（结果含 external_name）。
	s.notifyNameWrite()
	return created, nil
}

// ErrV2ModelLegacyRates v2 模型上的三段价写入（40901）：v2 生效时 sale_rates 归档只读，
// 手改三段不会参与计费——放行会让运营误以为改价成功。401/409 语义：换路径（应用参考价
// /恢复三段口径）可解，不是服务故障。
func ErrV2ModelLegacyRates() *APIError {
	return errConflict("该模型已切换 v2 目录价，三段价不参与计费；请用「应用参考价」更新 v2 价，或先「恢复三段口径」")
}

// isV2Priced 报告模型当前是否生效 v2 售价口径（sale_v2 存在且可解析）。
// 供写路径拦截三段价修改（v2 生效时 sale_rates 不参与计费，静默接受 = 假改价）。
func (s *Service) isV2Priced(ctx context.Context, id int64) bool {
	raw, err := s.store.GetSaleV2(ctx, id)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return false
	}
	_, e := billing.V2PricesFromTree(raw)
	return e == nil
}

// UpdateModel 更新对外模型。不存在 → 40401；对外名冲突（改到其它已存在名）→ 40901；
// v2 模型上修改三段价/时段/分档 → 40901（v2 行不参与这些字段的计费，避免假改价）。
func (s *Service) UpdateModel(ctx context.Context, id int64, in ExternalModelInput) (*ExternalModel, error) {
	if err := s.validateInput(in); err != nil {
		return nil, err
	}
	existing, err := s.store.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("get external model: %w", err)
	}
	// v2 生效时三段价/时段/分档都不参与计费：手改只会造成「页面改了、实际没变」，
	// 统一 409 引导走 apply-catalog / revert-legacy。
	if s.isV2Priced(ctx, id) {
		if !ratesEqual(in.SaleRates, existing.SaleRates) ||
			!timeConfigEqual(in.TimeConfig, existing.TimeConfig) ||
			!tiersEqual(in.ContextTiers, existing.ContextTiers) {
			return nil, ErrV2ModelLegacyRates()
		}
	}
	// 别名命名空间校验（更新时排除自身 external_name）。
	aliases, err := s.validateAliases(ctx, in.Aliases, in.ExternalName, id)
	if err != nil {
		return nil, err
	}
	if in.ExternalName != existing.ExternalName {
		if other, err := s.store.GetByName(ctx, in.ExternalName); err == nil && other.ID != id {
			return nil, errConflict("模型外部名已存在")
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("check external name: %w", err)
		}
		// 跨表重名：改名后不得与任意 Auto 名冲突。
		if err := s.checkAutoName(ctx, in.ExternalName); err != nil {
			return nil, err
		}
		// 反向命名空间：改名后不得撞其他模型的别名。
		if err := s.checkExternalNameAliasCollision(ctx, in.ExternalName, id); err != nil {
			return nil, err
		}
	}

	m := &ExternalModel{
		ID:           id,
		ExternalName: in.ExternalName,
		Description:  in.Description,
		Enabled:      normalizeEnabled(in.Enabled, existing.Enabled),
		SaleRates:    in.SaleRates,
		TimeConfig:   in.TimeConfig,
		ContextTiers: in.ContextTiers,
		Aliases:      aliases,
		MagpieModel:  normalizeMagpieModel(in.MagpieModel),
	}
	// nil = 不改动绑定；""（显式空）→ 解绑。
	if in.BoundInternalRef != nil {
		m.BoundInternalRef = normalizeBound(in.BoundInternalRef)
	} else {
		m.BoundInternalRef = existing.BoundInternalRef
	}
	// 转发真源 MagpieModel 与绑定保持一致：没显式给 MagpieModel 时，跟随绑定值。
	if normalizeMagpieModel(in.MagpieModel) == nil && m.BoundInternalRef != nil {
		m.MagpieModel = m.BoundInternalRef
	}
	if err := s.store.Update(ctx, m); err != nil {
		if errors.Is(err, ErrNameExists) {
			return nil, errConflict("模型外部名已存在")
		}
		if errors.Is(err, ErrMagpieModelExists) {
			return nil, errConflict("该代理模型已被其他对外模型映射")
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("update external model: %w", err)
	}
	// 缓存失效：外部名/启用态可能变化，旧名与新名两条键都需立即失效（写路径显式失效，无 TTL）。
	s.store.invalidateExternalName(existing.ExternalName)
	s.store.invalidateExternalName(in.ExternalName)
	// 别名键（旧集合 + 新集合）一并失效，避免改名/改别名后旧别名滞留正/负缓存。
	for _, a := range existing.Aliases {
		s.store.invalidateExternalName(a)
	}
	for _, a := range aliases {
		s.store.invalidateExternalName(a)
	}
	// 跨包失效：external_name/enabled 变更影响 automodel.ResolveMembers 结果，通知其失效缓存。
	s.notifyNameWrite()
	return s.store.GetByID(ctx, id)
}

// ListModels 按 enabled 过滤查询对外模型。
func (s *Service) ListModels(ctx context.Context, enabled *bool) ([]ExternalModel, error) {
	models, err := s.store.List(ctx, enabled)
	if err != nil {
		return nil, fmt.Errorf("list external models: %w", err)
	}
	return models, nil
}

// BatchDeleteModels 批量删除对外模型。
func (s *Service) BatchDeleteModels(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, errBadRequest("未指定要删除的模型")
	}
	n, err := s.store.BatchDelete(ctx, ids)
	if err != nil {
		return 0, fmt.Errorf("batch delete external models: %w", err)
	}
	// 缓存失效：批量删除无旧名可依（仅 id），整体清空对外名缓存（写路径显式失效，无 TTL）。
	s.store.invalidateAllExternalNames()
	// 跨包失效：删除使部分 external_name 不再存在，通知 automodel 失效其解析缓存。
	s.notifyNameWrite()
	return n, nil
}

// PriceReference 返回该模型的 models.dev 参考价；缓存无此项返回 40401。
func (s *Service) PriceReference(ctx context.Context, id int64) (*PriceRef, error) {
	m, err := s.store.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("get external model: %w", err)
	}
	if s.pricer == nil {
		return nil, errInternal()
	}
	ref, ok := s.pricer.ReferencePrice(m.ExternalName)
	if !ok {
		return nil, errNotFound("models.dev 尚无该模型价格")
	}
	return &ref, nil
}

// ApplyPrice 把 models.dev 参考价折算后的人民币倍率应用到售价 input/output/cache_read，
// 其余键保持不变，更新入库（三段口径无缓存写/推理段，models.dev 对应价格忽略）。
// v2 生效的模型拒绝（40901）：一键应用写的是旧三段，对 v2 行不生效，会假成功。
func (s *Service) ApplyPrice(ctx context.Context, id int64) (*ExternalModel, error) {
	if s.isV2Priced(ctx, id) {
		return nil, ErrV2ModelLegacyRates()
	}
	m, err := s.store.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("get external model: %w", err)
	}
	if s.pricer == nil {
		return nil, errInternal()
	}
	ref, ok := s.pricer.ReferencePrice(m.ExternalName)
	if !ok {
		return nil, errNotFound("models.dev 尚无该模型价格")
	}
	if m.SaleRates == nil {
		m.SaleRates = billing.Rates{}
	}
	if ref.Input > 0 {
		m.SaleRates["input"] = ref.Input
	}
	if ref.Output > 0 {
		m.SaleRates["output"] = ref.Output
	}
	if ref.CacheRead > 0 {
		m.SaleRates["cache_read"] = ref.CacheRead
	}
	if err := s.store.ApplySaleRates(ctx, id, m.SaleRates); err != nil {
		return nil, fmt.Errorf("apply sale rates: %w", err)
	}
	// 缓存失效：售价变化会使 GetByExternalName 缓存的模型快照过期，按对外名立即失效（无 TTL）。
	s.store.invalidateExternalName(m.ExternalName)
	// 跨包失效：统一通知 automodel 失效解析缓存（与其它写路径一致，避免口径不一致）。
	s.notifyNameWrite()
	return s.store.GetByID(ctx, id)
}

// currentSalePrice 读取模型的当前生效售价：sale_v2 存在且可解析 → v2 四段价；
// 否则回落旧三段 sale_rates（cache_write 按 0）。返回 (价格视图, 口径)。
func (s *Service) currentSalePrice(ctx context.Context, id int64, legacy billing.Rates) (PriceView, string) {
	raw, err := s.store.GetSaleV2(ctx, id)
	if err == nil && len(raw) > 0 && string(raw) != "null" {
		if p, e := billing.V2PricesFromTree(raw); e == nil {
			return PriceView{Input: p.Input, Output: p.Output, CacheRead: p.CacheRead, CacheWrite: p.CacheWrite}, "v2"
		}
	}
	return PriceView{
		Input:     legacy["input"],
		Output:    legacy["output"],
		CacheRead: legacy["cache_read"],
	}, "legacy"
}

// ApplyCatalog 把 models.dev 目录参考价应用到对外模型售价。
//
// DryRun（默认 true）只返回 Before/After 与差异，不落库；确认后写 external_models.sale_v2
// （v2 形状），旧三段 sale_rates 保持原样归档只读。provider/modelID 为空时按模型名推荐条目。
func (s *Service) ApplyCatalog(ctx context.Context, id int64, provider, modelID string, dryRun bool) (*CatalogApplyResult, error) {
	m, err := s.store.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("get external model: %w", err)
	}
	if s.pricer == nil {
		return nil, errInternal()
	}
	cp, ok := s.pricer.ResolveCatalog(provider, modelID, m.ExternalName)
	if !ok {
		return nil, errNotFound("models.dev 尚无该模型价格（或汇率未配置）")
	}
	before, mode := s.currentSalePrice(ctx, id, m.SaleRates)
	// 目录条目可能缺某些价段（sync 侧不过滤 0）：只覆盖 >0 的段，其余沿用当前生效价，
	// 避免把已配置的售价静默清零（少收）。cache_write 目录不提供，恒沿用 Before。
	cat := cp.Prices
	if cat.Input == 0 && cat.Output == 0 {
		return nil, errBadRequest("目录参考价 input/output 均为 0，已拒绝写入（请先在 models.dev 核对）")
	}
	after := before
	if cat.Input > 0 {
		after.Input = cat.Input
	}
	if cat.Output > 0 {
		after.Output = cat.Output
	}
	if cat.CacheRead > 0 {
		after.CacheRead = cat.CacheRead
	}
	changed := before != after
	res := &CatalogApplyResult{
		DryRun:  dryRun,
		Mode:    mode,
		Source:  cp.Source,
		Before:  before,
		After:   after,
		Changed: changed,
	}
	if !cp.UpdatedAt.IsZero() {
		res.UpdatedAt = cp.UpdatedAt.Format(time.RFC3339)
	}
	if dryRun {
		return res, nil
	}
	raw, err := billing.BuildV2CostTree(billing.V2Prices{
		Input: after.Input, Output: after.Output, CacheRead: after.CacheRead, CacheWrite: after.CacheWrite,
	})
	if err != nil {
		return nil, errBadRequest("目录参考价非法：" + err.Error())
	}
	// 目录折算不带 multipliers：重应用时保留旧 v2 树里人工配置的规则，不静默清除。
	if oldRaw, e := s.store.GetSaleV2(ctx, id); e == nil {
		raw = billing.PreserveMultipliers(raw, oldRaw)
	}
	if err := s.store.ApplySaleV2(ctx, id, raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("apply sale_v2: %w", err)
	}
	// 缓存失效：售价口径变化影响 GetByExternalName 缓存的模型快照，按对外名（含别名）立即失效。
	s.store.invalidateExternalName(m.ExternalName)
	for _, a := range m.Aliases {
		s.store.invalidateExternalName(a)
	}
	s.notifyNameWrite()
	return res, nil
}

// RevertSaleV2 清除 v2 售价形状，显式回到旧三段口径（sale_rates）。
func (s *Service) RevertSaleV2(ctx context.Context, id int64) (*ExternalModel, error) {
	m, err := s.store.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("get external model: %w", err)
	}
	if err := s.store.ClearSaleV2(ctx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound("模型不存在")
		}
		return nil, fmt.Errorf("clear sale_v2: %w", err)
	}
	s.store.invalidateExternalName(m.ExternalName)
	for _, a := range m.Aliases {
		s.store.invalidateExternalName(a)
	}
	s.notifyNameWrite()
	return s.store.GetByID(ctx, id)
}

// SaleV2IDs 返回已切换到 v2 售价口径的模型 id 集合（管理端列表标注口径用）。
func (s *Service) SaleV2IDs(ctx context.Context) (map[int64]bool, error) {
	return s.store.SaleV2IDs(ctx)
}

// V2PriceOf 读取某模型的 v2 四段价（管理端编辑页回显现价）。
// 无 v2 或形状不可解析时返回错误。
func (s *Service) V2PriceOf(ctx context.Context, id int64) (PriceView, error) {
	raw, err := s.store.GetSaleV2(ctx, id)
	if err != nil {
		return PriceView{}, fmt.Errorf("get sale_v2: %w", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return PriceView{}, sql.ErrNoRows
	}
	p, err := billing.V2PricesFromTree(raw)
	if err != nil {
		return PriceView{}, fmt.Errorf("parse sale_v2: %w", err)
	}
	return PriceView{Input: p.Input, Output: p.Output, CacheRead: p.CacheRead, CacheWrite: p.CacheWrite}, nil
}

// PriceCatalog 按关键词搜索 models.dev 价格目录；返回条目列表与同步元信息。
// 无价格源返回空列表与零值时间。
func (s *Service) PriceCatalog(ctx context.Context, q string) ([]CatalogEntry, time.Time, int, error) {
	if s.pricer == nil {
		return []CatalogEntry{}, time.Time{}, 0, nil
	}
	list := s.pricer.SearchPrices(q)
	return list, s.pricer.LastUpdated(), len(list), nil
}

// SyncPricesResult 批量同步结果。
type SyncPricesResult struct {
	Updated []string `json:"Updated"`
	Skipped []string `json:"Skipped"`
}

// SyncPrices 用 models.dev 参考价折算后的人民币倍率批量刷新所有对外模型的售价；
// models.dev 中无参考价的模型跳过；v2 生效的模型跳过（旧三段不参与计费，避免假改价）。
func (s *Service) SyncPrices(ctx context.Context) (*SyncPricesResult, error) {
	if s.pricer == nil {
		return nil, errInternal()
	}
	// 一次查出全部 v2 行：批量同步里跳过（不写 sale_rates，也不计入 Updated/Skipped 语义歧义）。
	v2ids, err := s.SaleV2IDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list v2 models: %w", err)
	}
	models, err := s.store.List(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list external models: %w", err)
	}
	res := &SyncPricesResult{Updated: []string{}, Skipped: []string{}}
	// 缓存失效：只要有任何一行售价成功写入，就必须失效一次——用 defer 保证即便中途出错提前
	// return 也会执行（否则已提交的售价变更会因对外名缓存无 TTL 而无限期滞留旧价）。
	// 统一在循环后整体清空一次，避免循环内逐次清空造成写放大；随后跨包失效 automodel 解析缓存。
	invalidated := false
	defer func() {
		if invalidated {
			s.store.invalidateAllExternalNames()
			s.notifyNameWrite()
		}
	}()
	for _, m := range models {
		if v2ids[m.ID] {
			continue // v2 生效：三段价不参与计费，跳过不报「已更新」
		}
		ref, ok := s.pricer.ReferencePrice(m.ExternalName)
		if !ok {
			res.Skipped = append(res.Skipped, m.ExternalName)
			continue
		}
		rates := m.SaleRates
		if rates == nil {
			rates = billing.Rates{}
		}
		if ref.Input > 0 {
			rates["input"] = ref.Input
		}
		if ref.Output > 0 {
			rates["output"] = ref.Output
		}
		if ref.CacheRead > 0 {
			rates["cache_read"] = ref.CacheRead
		}
		if err := s.store.ApplySaleRates(ctx, m.ID, rates); err != nil {
			return nil, fmt.Errorf("apply sale rates for %s: %w", m.ExternalName, err)
		}
		invalidated = true
		res.Updated = append(res.Updated, m.ExternalName)
	}
	return res, nil
}

// SetReadCacheEnabled 开关对外模型名读缓存（默认开启）；关闭后 GetByExternalName 直查 DB。
// 由装配层在启动时按配置设置，属于「直查 fallback 安全开关」。
func (s *Service) SetReadCacheEnabled(on bool) { s.store.SetReadCacheEnabled(on) }

// ratesEqual 判定两份三段价是否等值（nil 与空表等价；逐键比较，多出的未知键参与比较——
// v2 拦截是防假改价，从严不错放）。
func ratesEqual(a, b billing.Rates) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || av != bv {
			return false
		}
	}
	return true
}

// timeConfigEqual 判定时段配置是否等值（指针 nil 归一等价；JSON 序列化比较）。
func timeConfigEqual(a, b *billing.TimeCoeffConfig) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

// tiersEqual 判定上下文分档是否等值（nil 与空切片等价；JSON 序列化比较）。
func tiersEqual(a, b []billing.TierRule) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}
