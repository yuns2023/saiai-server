package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"go.uber.org/zap"
)

var (
	openAIModelDatePattern = regexp.MustCompile(`-(?:\d{8}|\d{4}-\d{2}-\d{2})$`)
)

// LiteLLMModelPricing LiteLLM价格数据结构
// 只保留我们需要的字段，使用指针来处理可能缺失的值
type LiteLLMModelPricing struct {
	ResolvedModel                          string  `json:"-"`
	InputCostPerToken                      float64 `json:"input_cost_per_token"`
	InputCostPerTokenAbove272k             float64 `json:"input_cost_per_token_above_272k_tokens"`
	InputCostPerTokenPriority              float64 `json:"input_cost_per_token_priority"`
	OutputCostPerToken                     float64 `json:"output_cost_per_token"`
	OutputCostPerTokenAbove272k            float64 `json:"output_cost_per_token_above_272k_tokens"`
	OutputCostPerTokenPriority             float64 `json:"output_cost_per_token_priority"`
	CacheCreationInputTokenCost            float64 `json:"cache_creation_input_token_cost"`
	CacheCreationInputTokenCostAbove272k   float64 `json:"cache_creation_input_token_cost_above_272k_tokens"`
	CacheCreationInputTokenCostPriority    float64 `json:"cache_creation_input_token_cost_priority"`
	CacheCreationInputTokenCostAbove1hr    float64 `json:"cache_creation_input_token_cost_above_1hr"`
	CacheReadInputTokenCost                float64 `json:"cache_read_input_token_cost"`
	CacheReadInputTokenCostAbove272k       float64 `json:"cache_read_input_token_cost_above_272k_tokens"`
	CacheReadInputTokenCostPriority        float64 `json:"cache_read_input_token_cost_priority"`
	LongContextInputTokenThreshold         int     `json:"long_context_input_token_threshold,omitempty"`
	LongContextInputCostMultiplier         float64 `json:"long_context_input_cost_multiplier,omitempty"`
	LongContextOutputCostMultiplier        float64 `json:"long_context_output_cost_multiplier,omitempty"`
	LongContextCacheCreationCostMultiplier float64 `json:"long_context_cache_creation_cost_multiplier,omitempty"`
	LongContextCacheReadCostMultiplier     float64 `json:"long_context_cache_read_cost_multiplier,omitempty"`
	SupportsServiceTier                    bool    `json:"supports_service_tier"`
	LiteLLMProvider                        string  `json:"litellm_provider"`
	Mode                                   string  `json:"mode"`
	SupportsPromptCaching                  bool    `json:"supports_prompt_caching"`
	OutputCostPerImage                     float64 `json:"output_cost_per_image"` // 图片生成模型每张图片价格
	InputCostPerImageToken                 float64 `json:"input_cost_per_image_token"`
	OutputCostPerImageToken                float64 `json:"output_cost_per_image_token"`
	// NoPriorityTier is set by applyReferencePricingCorrections, never by the feed.
	NoPriorityTier bool `json:"-"`
}

// PricingRemoteClient 远程价格数据获取接口
type PricingRemoteClient interface {
	FetchPricingJSON(ctx context.Context, url string) ([]byte, error)
	FetchHashText(ctx context.Context, url string) (string, error)
}

// LiteLLMRawEntry 用于解析原始JSON数据
type LiteLLMRawEntry struct {
	InputCostPerToken                      *float64 `json:"input_cost_per_token"`
	InputCostPerTokenAbove200k             *float64 `json:"input_cost_per_token_above_200k_tokens"`
	InputCostPerTokenAbove272k             *float64 `json:"input_cost_per_token_above_272k_tokens"`
	InputCostPerTokenPriority              *float64 `json:"input_cost_per_token_priority"`
	OutputCostPerToken                     *float64 `json:"output_cost_per_token"`
	OutputCostPerTokenAbove200k            *float64 `json:"output_cost_per_token_above_200k_tokens"`
	OutputCostPerTokenAbove272k            *float64 `json:"output_cost_per_token_above_272k_tokens"`
	OutputCostPerTokenPriority             *float64 `json:"output_cost_per_token_priority"`
	CacheCreationInputTokenCost            *float64 `json:"cache_creation_input_token_cost"`
	CacheCreationInputTokenCostAbove272k   *float64 `json:"cache_creation_input_token_cost_above_272k_tokens"`
	CacheCreationInputTokenCostPriority    *float64 `json:"cache_creation_input_token_cost_priority"`
	CacheCreationInputTokenCostAbove1hr    *float64 `json:"cache_creation_input_token_cost_above_1hr"`
	CacheReadInputTokenCost                *float64 `json:"cache_read_input_token_cost"`
	CacheReadInputTokenCostAbove200k       *float64 `json:"cache_read_input_token_cost_above_200k_tokens"`
	CacheReadInputTokenCostAbove272k       *float64 `json:"cache_read_input_token_cost_above_272k_tokens"`
	CacheReadInputTokenCostPriority        *float64 `json:"cache_read_input_token_cost_priority"`
	LongContextInputTokenThreshold         *int     `json:"long_context_input_token_threshold"`
	LongContextInputCostMultiplier         *float64 `json:"long_context_input_cost_multiplier"`
	LongContextOutputCostMultiplier        *float64 `json:"long_context_output_cost_multiplier"`
	LongContextCacheCreationCostMultiplier *float64 `json:"long_context_cache_creation_cost_multiplier"`
	LongContextCacheReadCostMultiplier     *float64 `json:"long_context_cache_read_cost_multiplier"`
	SupportsServiceTier                    bool     `json:"supports_service_tier"`
	LiteLLMProvider                        string   `json:"litellm_provider"`
	Mode                                   string   `json:"mode"`
	SupportsPromptCaching                  bool     `json:"supports_prompt_caching"`
	OutputCostPerImage                     *float64 `json:"output_cost_per_image"`
	InputCostPerImageToken                 *float64 `json:"input_cost_per_image_token"`
	OutputCostPerImageToken                *float64 `json:"output_cost_per_image_token"`
}

// PricingService 动态价格服务
type PricingService struct {
	// syncMu serializes feed downloads (scheduled sync and ForceUpdate), so
	// replacements and their change events happen in order.
	syncMu         sync.Mutex
	writerMu       sync.Mutex
	cfg            *config.Config
	remoteClient   PricingRemoteClient
	mu             sync.RWMutex
	pricingData    map[string]*LiteLLMModelPricing
	lastUpdated    time.Time
	localHash      string
	modelAliases   map[string]string
	modelOverrides map[string]ModelPriceOverride
	configHash     string
	priceSource    string

	feedChangeMu       sync.Mutex
	feedChangeHandler  func(PricingFeedChange)
	pendingFeedChanges []PricingFeedChange

	// 停止信号
	stopCh chan struct{}
	wg     sync.WaitGroup
}

// NewPricingService 创建价格服务
func NewPricingService(cfg *config.Config, remoteClient PricingRemoteClient) *PricingService {
	s := &PricingService{
		cfg:          cfg,
		remoteClient: remoteClient,
		pricingData:  make(map[string]*LiteLLMModelPricing),
		modelAliases: map[string]string{
			"claude-fable-5.1": "claude-fable-5",
			"claude-fable-5-1": "claude-fable-5",
		},
		stopCh: make(chan struct{}),
	}
	s.updateConfigHashLocked()
	return s
}

// SetModelAliases replaces request-model -> pricing-model aliases used by
// billing lookups. It never changes upstream model routing.
func (s *PricingService) SetModelAliases(aliases map[string]string) {
	s.writerMu.Lock()
	defer s.writerMu.Unlock()
	normalized := make(map[string]string, len(aliases))
	for requestModel, pricingModel := range aliases {
		requestModel = strings.ToLower(strings.TrimSpace(requestModel))
		pricingModel = strings.ToLower(strings.TrimSpace(pricingModel))
		if requestModel != "" && pricingModel != "" && requestModel != pricingModel {
			normalized[requestModel] = pricingModel
		}
	}
	s.mu.Lock()
	s.modelAliases = normalized
	s.updateConfigHashLocked()
	s.mu.Unlock()
}

// Initialize 初始化价格服务
func (s *PricingService) Initialize() error {
	// 确保数据目录存在
	if err := os.MkdirAll(s.cfg.Pricing.DataDir, 0755); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to create data directory: %v", err)
	}

	// 首次加载价格数据
	if err := s.checkAndUpdatePricing(); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Initial load failed, using fallback: %v", err)
		if err := s.useFallbackPricing(); err != nil {
			return fmt.Errorf("failed to load pricing data: %w", err)
		}
	}

	// 启动定时更新
	s.startUpdateScheduler()

	logger.LegacyPrintf("service.pricing", "[Pricing] Service initialized with %d models", len(s.pricingData))
	return nil
}

// Stop 停止价格服务
func (s *PricingService) Stop() {
	close(s.stopCh)
	s.wg.Wait()
	logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Service stopped")
}

// startUpdateScheduler 启动定时更新调度器
func (s *PricingService) startUpdateScheduler() {
	// 定期检查哈希更新
	hashInterval := time.Duration(s.cfg.Pricing.HashCheckIntervalMinutes) * time.Minute
	if hashInterval < time.Minute {
		hashInterval = 10 * time.Minute
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(hashInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				if err := s.syncWithRemote(); err != nil {
					logger.LegacyPrintf("service.pricing", "[Pricing] Sync failed: %v", err)
				}
			case <-s.stopCh:
				return
			}
		}
	}()

	logger.LegacyPrintf("service.pricing", "[Pricing] Update scheduler started (check every %v)", hashInterval)
}

// checkAndUpdatePricing 检查并更新价格数据
// A local copy is loaded first, so a refresh of a stale copy can be compared
// against it; a corrupt copy is still repaired from the remote feed.
func (s *PricingService) checkAndUpdatePricing() error {
	pricingFile := s.getPricingFilePath()

	info, err := os.Stat(pricingFile)
	if err != nil {
		if os.IsNotExist(err) {
			logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Local pricing file not found, downloading...")
		}
		return s.downloadPricingData()
	}

	loadErr := s.loadPricingData(pricingFile)
	fileAge := time.Since(info.ModTime())
	maxAge := time.Duration(s.cfg.Pricing.UpdateIntervalHours) * time.Hour
	if loadErr == nil && fileAge <= maxAge {
		return nil
	}
	if loadErr != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Local file unusable, downloading: %v", loadErr)
	} else {
		logger.LegacyPrintf("service.pricing", "[Pricing] Local file is %v old, updating...", fileAge.Round(time.Hour))
	}
	if err := s.downloadPricingData(); err != nil {
		if loadErr != nil {
			logger.LegacyPrintf("service.pricing", "[Pricing] Download failed: %v", err)
			return loadErr
		}
		logger.LegacyPrintf("service.pricing", "[Pricing] Download failed, using existing file: %v", err)
	}
	return nil
}

// syncWithRemote 与远程同步（基于哈希校验）
func (s *PricingService) syncWithRemote() error {
	pricingFile := s.getPricingFilePath()

	// 计算本地文件哈希
	localHash, err := s.computeFileHash(pricingFile)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to compute local hash: %v", err)
		return s.downloadPricingData()
	}

	// 如果配置了哈希URL，从远程获取哈希进行比对
	if s.cfg.Pricing.HashURL != "" {
		remoteHash, err := s.fetchRemoteHash()
		if err != nil {
			logger.LegacyPrintf("service.pricing", "[Pricing] Failed to fetch remote hash: %v", err)
			return nil // 哈希获取失败不影响正常使用
		}

		if remoteHash != localHash {
			logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Remote hash differs, downloading new version...")
			return s.downloadPricingData()
		}
		logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Hash check passed, no update needed")
		return nil
	}

	// 没有哈希 URL 时仍按调度周期拉取远程文件并用内容 hash 比较。
	// 价格表较小，直接比对能避免新模型价格被本地 mtime 卡住一个完整更新周期。
	return s.downloadPricingDataIfChanged(localHash)
}

// downloadPricingData 从远程下载价格数据
func (s *PricingService) downloadPricingData() error {
	return s.downloadPricingDataWithLocalHash("")
}

func (s *PricingService) downloadPricingDataIfChanged(localHash string) error {
	return s.downloadPricingDataWithLocalHash(localHash)
}

// A non-empty localHash only asks for a replacement when the remote content
// differs from the data in memory (not the file hash the caller computed,
// which can be stale by the time syncMu is acquired).
func (s *PricingService) downloadPricingDataWithLocalHash(localHash string) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	remoteURL, err := s.validatePricingURL(s.cfg.Pricing.RemoteURL)
	if err != nil {
		return err
	}
	logger.LegacyPrintf("service.pricing", "[Pricing] Downloading from %s", remoteURL)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var expectedHash string
	if strings.TrimSpace(s.cfg.Pricing.HashURL) != "" {
		expectedHash, err = s.fetchRemoteHash()
		if err != nil {
			return fmt.Errorf("fetch remote hash: %w", err)
		}
	}

	body, err := s.remoteClient.FetchPricingJSON(ctx, remoteURL)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}

	actualHash := sha256.Sum256(body)
	hashStr := hex.EncodeToString(actualHash[:])

	if expectedHash != "" {
		if !strings.EqualFold(expectedHash, hashStr) {
			return fmt.Errorf("pricing hash mismatch")
		}
	}

	if localHash != "" && strings.EqualFold(s.currentPricingHash(), hashStr) && s.hasLoadedPricingData() {
		// Repair a local copy whose earlier write failed, so a restart does
		// not load older prices.
		if fileHash, err := s.computeFileHash(s.getPricingFilePath()); err != nil || !strings.EqualFold(fileHash, hashStr) {
			s.savePricingFiles(body, hashStr)
		}
		logger.LegacyPrintf("service.pricing", "%s", "[Pricing] Remote content hash matches loaded data, no update needed")
		return nil
	}

	// 解析JSON数据（使用灵活的解析方式）
	data, err := s.parsePricingData(body)
	if err != nil {
		return fmt.Errorf("parse pricing data: %w", err)
	}

	s.savePricingFiles(body, hashStr)

	// 更新内存数据. The previous data and the pricing configuration are
	// captured in the same critical section, so a change event compares both
	// feeds under one configuration.
	s.writerMu.Lock()
	s.mu.Lock()
	change := PricingFeedChange{OldHash: s.localHash, NewHash: hashStr, ConfigHash: s.configHash, At: time.Now()}
	oldData, oldSource := s.pricingData, s.priceSource
	aliases := make(map[string]string, len(s.modelAliases))
	for k, v := range s.modelAliases {
		aliases[k] = v
	}
	overrides := cloneOverrides(s.modelOverrides)
	s.pricingData = data
	s.priceSource = "remote"
	s.lastUpdated = change.At
	s.localHash = hashStr
	s.mu.Unlock()
	s.writerMu.Unlock()

	logger.LegacyPrintf("service.pricing", "[Pricing] Downloaded %d models successfully", len(data))
	if len(oldData) > 0 && !strings.EqualFold(change.OldHash, hashStr) {
		change.Old = newPricingSnapshotService(s.cfg, oldData, change.OldHash, oldSource, aliases, overrides)
		change.New = newPricingSnapshotService(s.cfg, data, hashStr, "remote", aliases, overrides)
		s.publishFeedChange(change)
	}
	return nil
}

// savePricingFiles 保存到本地文件和哈希
func (s *PricingService) savePricingFiles(body []byte, hashStr string) {
	if err := os.WriteFile(s.getPricingFilePath(), body, 0644); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to save file: %v", err)
	}
	if err := os.WriteFile(s.getHashFilePath(), []byte(hashStr+"\n"), 0644); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to save hash: %v", err)
	}
}

func (s *PricingService) currentPricingHash() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.localHash
}

func (s *PricingService) hasLoadedPricingData() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.pricingData) > 0
}

// parsePricingData 解析价格数据（处理各种格式）
func (s *PricingService) parsePricingData(body []byte) (map[string]*LiteLLMModelPricing, error) {
	// 首先解析为 map[string]json.RawMessage
	var rawData map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawData); err != nil {
		return nil, fmt.Errorf("parse raw JSON: %w", err)
	}

	result := make(map[string]*LiteLLMModelPricing)
	skipped := 0

	for modelName, rawEntry := range rawData {
		// 跳过 sample_spec 等文档条目
		if modelName == "sample_spec" {
			continue
		}

		// 尝试解析每个条目
		var entry LiteLLMRawEntry
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			skipped++
			continue
		}

		// 只保留有有效价格的条目
		if entry.InputCostPerToken == nil && entry.OutputCostPerToken == nil {
			continue
		}

		pricing := &LiteLLMModelPricing{
			ResolvedModel:         modelName,
			LiteLLMProvider:       entry.LiteLLMProvider,
			Mode:                  entry.Mode,
			SupportsPromptCaching: entry.SupportsPromptCaching,
			SupportsServiceTier:   entry.SupportsServiceTier,
		}

		if entry.InputCostPerToken != nil {
			pricing.InputCostPerToken = *entry.InputCostPerToken
		}
		if entry.InputCostPerTokenAbove272k != nil {
			pricing.InputCostPerTokenAbove272k = *entry.InputCostPerTokenAbove272k
		}
		if entry.InputCostPerTokenPriority != nil {
			pricing.InputCostPerTokenPriority = *entry.InputCostPerTokenPriority
		}
		if entry.OutputCostPerToken != nil {
			pricing.OutputCostPerToken = *entry.OutputCostPerToken
		}
		if entry.OutputCostPerTokenAbove272k != nil {
			pricing.OutputCostPerTokenAbove272k = *entry.OutputCostPerTokenAbove272k
		}
		if entry.OutputCostPerTokenPriority != nil {
			pricing.OutputCostPerTokenPriority = *entry.OutputCostPerTokenPriority
		}
		if entry.CacheCreationInputTokenCost != nil {
			pricing.CacheCreationInputTokenCost = *entry.CacheCreationInputTokenCost
		}
		if entry.CacheCreationInputTokenCostAbove272k != nil {
			pricing.CacheCreationInputTokenCostAbove272k = *entry.CacheCreationInputTokenCostAbove272k
		}
		if entry.CacheCreationInputTokenCostPriority != nil {
			pricing.CacheCreationInputTokenCostPriority = *entry.CacheCreationInputTokenCostPriority
		}
		if entry.CacheCreationInputTokenCostAbove1hr != nil {
			pricing.CacheCreationInputTokenCostAbove1hr = *entry.CacheCreationInputTokenCostAbove1hr
		}
		if entry.CacheReadInputTokenCost != nil {
			pricing.CacheReadInputTokenCost = *entry.CacheReadInputTokenCost
		}
		if entry.CacheReadInputTokenCostAbove272k != nil {
			pricing.CacheReadInputTokenCostAbove272k = *entry.CacheReadInputTokenCostAbove272k
		}
		if entry.CacheReadInputTokenCostPriority != nil {
			pricing.CacheReadInputTokenCostPriority = *entry.CacheReadInputTokenCostPriority
		}
		if entry.OutputCostPerImage != nil {
			pricing.OutputCostPerImage = *entry.OutputCostPerImage
		}
		if entry.InputCostPerImageToken != nil {
			pricing.InputCostPerImageToken = *entry.InputCostPerImageToken
		}
		if entry.OutputCostPerImageToken != nil {
			pricing.OutputCostPerImageToken = *entry.OutputCostPerImageToken
		}
		if entry.LongContextInputTokenThreshold != nil {
			pricing.LongContextInputTokenThreshold = *entry.LongContextInputTokenThreshold
		}
		if entry.LongContextInputCostMultiplier != nil {
			pricing.LongContextInputCostMultiplier = *entry.LongContextInputCostMultiplier
		}
		if entry.LongContextOutputCostMultiplier != nil {
			pricing.LongContextOutputCostMultiplier = *entry.LongContextOutputCostMultiplier
		}
		if entry.LongContextCacheCreationCostMultiplier != nil {
			pricing.LongContextCacheCreationCostMultiplier = *entry.LongContextCacheCreationCostMultiplier
		}
		if entry.LongContextCacheReadCostMultiplier != nil {
			pricing.LongContextCacheReadCostMultiplier = *entry.LongContextCacheReadCostMultiplier
		}

		applyReferencePricingCorrections(modelName, pricing)
		pricing.deriveAbove272kPolicy()
		if strings.HasPrefix(strings.ToLower(modelName), "xai/grok-") {
			pricing.deriveGrokAbove200kPolicy(entry.InputCostPerTokenAbove200k, entry.OutputCostPerTokenAbove200k, entry.CacheReadInputTokenCostAbove200k)
		}

		result[modelName] = pricing
	}

	// Ensure xai/grok-4.7-build-fast (2x xai/grok-4.7) remains available even
	// after remote LiteLLM pricing feed refreshes that omit the build-fast tier.
	if _, exists := result["xai/grok-4.7-build-fast"]; !exists {
		if base, ok := result["xai/grok-4.7"]; ok && base != nil {
			fast := *base
			fast.ResolvedModel = "xai/grok-4.7-build-fast"
			fast.InputCostPerToken = base.InputCostPerToken * 2
			fast.OutputCostPerToken = base.OutputCostPerToken * 2
			fast.CacheReadInputTokenCost = base.CacheReadInputTokenCost * 2
			fast.InputCostPerImageToken = base.InputCostPerImageToken * 2
			if fast.LongContextInputTokenThreshold <= 0 {
				fast.LongContextInputTokenThreshold = 200000
				fast.LongContextInputCostMultiplier = 2
				fast.LongContextOutputCostMultiplier = 2
				fast.LongContextCacheReadCostMultiplier = 2
			}
			result["xai/grok-4.7-build-fast"] = &fast
		}
	}

	if skipped > 0 {
		logger.LegacyPrintf("service.pricing", "[Pricing] Skipped %d invalid entries", skipped)
	}

	if len(result) == 0 {
		return nil, fmt.Errorf("no valid pricing entries found")
	}

	return result, nil
}

func (p *LiteLLMModelPricing) deriveAbove272kPolicy() {
	if p == nil {
		return
	}
	if p.InputCostPerTokenAbove272k <= 0 && p.OutputCostPerTokenAbove272k <= 0 &&
		p.CacheCreationInputTokenCostAbove272k <= 0 && p.CacheReadInputTokenCostAbove272k <= 0 {
		return
	}
	if p.LongContextInputTokenThreshold <= 0 {
		p.LongContextInputTokenThreshold = 272000
	}
	if p.LongContextInputCostMultiplier <= 0 {
		p.LongContextInputCostMultiplier = pricingMultiplier(p.InputCostPerTokenAbove272k, p.InputCostPerToken)
	}
	if p.LongContextOutputCostMultiplier <= 0 {
		p.LongContextOutputCostMultiplier = pricingMultiplier(p.OutputCostPerTokenAbove272k, p.OutputCostPerToken)
	}
	if p.LongContextCacheCreationCostMultiplier <= 0 {
		p.LongContextCacheCreationCostMultiplier = pricingMultiplier(p.CacheCreationInputTokenCostAbove272k, p.CacheCreationInputTokenCost)
	}
	if p.LongContextCacheReadCostMultiplier <= 0 {
		p.LongContextCacheReadCostMultiplier = pricingMultiplier(p.CacheReadInputTokenCostAbove272k, p.CacheReadInputTokenCost)
	}
}

func (p *LiteLLMModelPricing) deriveGrokAbove200kPolicy(inputAbove200k, outputAbove200k, cacheReadAbove200k *float64) {
	if p == nil {
		return
	}
	var inA, outA, crA float64
	if inputAbove200k != nil {
		inA = *inputAbove200k
	}
	if outputAbove200k != nil {
		outA = *outputAbove200k
	}
	if cacheReadAbove200k != nil {
		crA = *cacheReadAbove200k
	}
	if inA <= 0 && outA <= 0 && crA <= 0 {
		return
	}
	if p.LongContextInputTokenThreshold <= 0 {
		p.LongContextInputTokenThreshold = 200000
	}
	if p.LongContextInputCostMultiplier <= 0 {
		p.LongContextInputCostMultiplier = pricingMultiplier(inA, p.InputCostPerToken)
	}
	if p.LongContextOutputCostMultiplier <= 0 {
		p.LongContextOutputCostMultiplier = pricingMultiplier(outA, p.OutputCostPerToken)
	}
	if p.LongContextCacheReadCostMultiplier <= 0 {
		p.LongContextCacheReadCostMultiplier = pricingMultiplier(crA, p.CacheReadInputTokenCost)
	}
}

func pricingMultiplier(aboveThreshold, base float64) float64 {
	if aboveThreshold <= 0 || base <= 0 {
		return 0
	}
	return aboveThreshold / base
}

// loadPricingData 从本地文件加载价格数据
func (s *PricingService) loadPricingData(filePath string) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read file failed: %w", err)
	}

	// 使用灵活的解析方式
	pricingData, err := s.parsePricingData(data)
	if err != nil {
		return fmt.Errorf("parse pricing data: %w", err)
	}

	// 计算哈希
	hash := sha256.Sum256(data)
	hashStr := hex.EncodeToString(hash[:])

	s.writerMu.Lock()
	defer s.writerMu.Unlock()
	s.mu.Lock()
	s.pricingData = pricingData
	s.priceSource = "local_cache"
	s.localHash = hashStr

	info, _ := os.Stat(filePath)
	if info != nil {
		s.lastUpdated = info.ModTime()
	} else {
		s.lastUpdated = time.Now()
	}
	s.mu.Unlock()

	logger.LegacyPrintf("service.pricing", "[Pricing] Loaded %d models from %s", len(pricingData), filePath)
	return nil
}

// useFallbackPricing 使用回退价格文件
func (s *PricingService) useFallbackPricing() error {
	fallbackFile := s.cfg.Pricing.FallbackFile

	if _, err := os.Stat(fallbackFile); os.IsNotExist(err) {
		return fmt.Errorf("fallback file not found: %s", fallbackFile)
	}

	logger.LegacyPrintf("service.pricing", "[Pricing] Using fallback file: %s", fallbackFile)

	// 复制到数据目录
	data, err := os.ReadFile(fallbackFile)
	if err != nil {
		return fmt.Errorf("read fallback failed: %w", err)
	}

	pricingFile := s.getPricingFilePath()
	if err := os.WriteFile(pricingFile, data, 0644); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to copy fallback: %v", err)
	}

	if err := s.loadPricingData(fallbackFile); err != nil {
		return err
	}
	s.mu.Lock()
	s.priceSource = "bundled_fallback"
	s.mu.Unlock()
	return nil
}

// fetchRemoteHash 从远程获取哈希值
func (s *PricingService) fetchRemoteHash() (string, error) {
	hashURL, err := s.validatePricingURL(s.cfg.Pricing.HashURL)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	hash, err := s.remoteClient.FetchHashText(ctx, hashURL)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(hash), nil
}

func (s *PricingService) validatePricingURL(raw string) (string, error) {
	if s.cfg != nil && !s.cfg.Security.URLAllowlist.Enabled {
		normalized, err := urlvalidator.ValidateURLFormat(raw, s.cfg.Security.URLAllowlist.AllowInsecureHTTP)
		if err != nil {
			return "", fmt.Errorf("invalid pricing url: %w", err)
		}
		return normalized, nil
	}
	normalized, err := urlvalidator.ValidateHTTPSURL(raw, urlvalidator.ValidationOptions{
		AllowedHosts:     s.cfg.Security.URLAllowlist.PricingHosts,
		RequireAllowlist: true,
		AllowPrivate:     s.cfg.Security.URLAllowlist.AllowPrivateHosts,
	})
	if err != nil {
		return "", fmt.Errorf("invalid pricing url: %w", err)
	}
	return normalized, nil
}

// computeFileHash 计算文件哈希
func (s *PricingService) computeFileHash(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

// GetModelPricing 获取模型价格（带模糊匹配）
func (s *PricingService) GetModelPricing(modelName string) *LiteLLMModelPricing {
	return s.ResolvePricing(modelName).Dynamic
}

func (s *PricingService) lookupModelPricingLocked(modelName string) *LiteLLMModelPricing {

	if modelName == "" {
		return nil
	}

	// 标准化模型名称（同时兼容 "models/xxx"、VertexAI 资源名等前缀）
	modelLower := strings.ToLower(strings.TrimSpace(modelName))
	modelLower = s.resolveAliasLocked(modelLower)
	lookupCandidates := s.buildModelLookupCandidates(modelLower)

	// 1. 精确匹配
	for _, candidate := range lookupCandidates {
		if candidate == "" {
			continue
		}
		if pricing, ok := s.pricingData[candidate]; ok {
			return pricing
		}
	}

	// 2. 处理常见的模型名称变体
	// claude-opus-4-5-20251101 -> claude-opus-4.5-20251101
	for _, candidate := range lookupCandidates {
		normalized := strings.ReplaceAll(candidate, "-4-5-", "-4.5-")
		if pricing, ok := s.pricingData[normalized]; ok {
			return pricing
		}
	}

	// 3. 尝试模糊匹配（去掉版本号后缀）
	// claude-opus-4-5-20251101 -> claude-opus-4.5
	baseName := s.extractBaseName(lookupCandidates[0])
	for _, key := range s.sortedModelNamesLocked() {
		pricing := s.pricingData[key]
		keyBase := s.extractBaseName(strings.ToLower(key))
		if keyBase == baseName {
			return pricing
		}
	}

	// 4. 基于模型系列匹配（Claude）
	if pricing := s.matchByModelFamily(lookupCandidates[0]); pricing != nil {
		return pricing
	}

	// 5. OpenAI 模型回退策略
	if strings.HasPrefix(lookupCandidates[0], "gpt-") {
		return s.matchOpenAIModel(lookupCandidates[0])
	}

	return nil
}

func (s *PricingService) buildModelLookupCandidates(modelLower string) []string {
	// Prefer canonical model name first (this also improves billing compatibility with "models/xxx").
	norm := normalizeModelNameForPricing(modelLower)
	candidates := []string{
		norm,
		modelLower,
	}
	if strings.HasPrefix(norm, "grok-") && !strings.Contains(norm, "/") {
		candidates = append(candidates, "xai/"+norm)
		if norm == "grok-4.7-build" {
			candidates = append(candidates, "grok-4.7", "xai/grok-4.7")
		}
	}
	candidates = append(candidates,
		strings.TrimPrefix(modelLower, "models/"),
		lastSegment(modelLower),
		lastSegment(strings.TrimPrefix(modelLower, "models/")),
	)

	seen := make(map[string]struct{}, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	if len(out) == 0 {
		return []string{modelLower}
	}
	return out
}

func normalizeModelNameForPricing(model string) string {
	// Common Gemini/VertexAI forms:
	// - models/gemini-2.0-flash-exp
	// - publishers/google/models/gemini-2.5-pro
	// - projects/.../locations/.../publishers/google/models/gemini-2.5-pro
	model = strings.TrimSpace(model)
	model = strings.TrimLeft(model, "/")
	model = strings.TrimPrefix(model, "models/")
	model = strings.TrimPrefix(model, "publishers/google/models/")

	if idx := strings.LastIndex(model, "/publishers/google/models/"); idx != -1 {
		model = model[idx+len("/publishers/google/models/"):]
	}
	if idx := strings.LastIndex(model, "/models/"); idx != -1 {
		model = model[idx+len("/models/"):]
	}

	model = strings.TrimLeft(model, "/")
	return model
}

func lastSegment(model string) string {
	if idx := strings.LastIndex(model, "/"); idx != -1 {
		return model[idx+1:]
	}
	return model
}

// extractBaseName 提取基础模型名称（去掉日期版本号）
func (s *PricingService) extractBaseName(model string) string {
	// 移除日期后缀 (如 -20251101, -20241022)
	parts := strings.Split(model, "-")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		// 跳过看起来像日期的部分（8位数字）
		if len(part) == 8 && isNumeric(part) {
			continue
		}
		// 跳过版本号（如 v1:0）
		if strings.Contains(part, ":") {
			continue
		}
		result = append(result, part)
	}
	return strings.Join(result, "-")
}

// matchByModelFamily 基于模型系列匹配
func (s *PricingService) matchByModelFamily(model string) *LiteLLMModelPricing {
	// Claude模型系列匹配规则
	familyPatterns := map[string][]string{
		"fable-5":    {"claude-fable-5"},
		"mythos-5":   {"claude-mythos-5", "claude-mythos-preview"},
		"opus-4.6":   {"claude-opus-4.6", "claude-opus-4-6"},
		"opus-4.5":   {"claude-opus-4.5", "claude-opus-4-5"},
		"opus-4":     {"claude-opus-4", "claude-3-opus"},
		"sonnet-4.5": {"claude-sonnet-4.5", "claude-sonnet-4-5"},
		"sonnet-4":   {"claude-sonnet-4", "claude-3-5-sonnet"},
		"sonnet-3.5": {"claude-3-5-sonnet", "claude-3.5-sonnet"},
		"sonnet-3":   {"claude-3-sonnet"},
		"haiku-3.5":  {"claude-3-5-haiku", "claude-3.5-haiku"},
		"haiku-3":    {"claude-3-haiku"},
	}

	// 确定模型属于哪个系列
	var matchedFamily string
	families := make([]string, 0, len(familyPatterns))
	for family := range familyPatterns {
		families = append(families, family)
	}
	sort.Slice(families, func(i, j int) bool {
		if len(families[i]) != len(families[j]) {
			return len(families[i]) > len(families[j])
		}
		return families[i] < families[j]
	})
	for _, family := range families {
		patterns := familyPatterns[family]
		for _, pattern := range patterns {
			if strings.Contains(model, pattern) || strings.Contains(model, strings.ReplaceAll(pattern, "-", "")) {
				matchedFamily = family
				break
			}
		}
		if matchedFamily != "" {
			break
		}
	}

	if matchedFamily == "" {
		// 简单的系列匹配
		if strings.Contains(model, "fable") {
			matchedFamily = "fable-5"
		} else if strings.Contains(model, "mythos") {
			matchedFamily = "mythos-5"
		} else if strings.Contains(model, "opus") {
			if strings.Contains(model, "4.5") || strings.Contains(model, "4-5") {
				matchedFamily = "opus-4.5"
			} else {
				matchedFamily = "opus-4"
			}
		} else if strings.Contains(model, "sonnet") {
			if strings.Contains(model, "4.5") || strings.Contains(model, "4-5") {
				matchedFamily = "sonnet-4.5"
			} else if strings.Contains(model, "3-5") || strings.Contains(model, "3.5") {
				matchedFamily = "sonnet-3.5"
			} else {
				matchedFamily = "sonnet-4"
			}
		} else if strings.Contains(model, "haiku") {
			if strings.Contains(model, "3-5") || strings.Contains(model, "3.5") {
				matchedFamily = "haiku-3.5"
			} else {
				matchedFamily = "haiku-3"
			}
		}
	}

	if matchedFamily == "" {
		return nil
	}

	// 在价格数据中查找该系列的模型
	patterns := familyPatterns[matchedFamily]
	for _, pattern := range patterns {
		for _, key := range s.sortedModelNamesLocked() {
			pricing := s.pricingData[key]
			keyLower := strings.ToLower(key)
			if strings.Contains(keyLower, pattern) {
				logger.LegacyPrintf("service.pricing", "[Pricing] Fuzzy matched %s -> %s", model, key)
				return pricing
			}
		}
	}

	return nil
}

// matchOpenAIModel OpenAI 模型归一化匹配策略。
// 这里只允许“同一模型的等价归一化”：
// 1. 去掉日期版本号，例如 gpt-5.4-mini-20260317 / gpt-5.4-mini-2026-03-17 -> gpt-5.4-mini
// 2. 若价格源本身提供了完全匹配的归一化候选，则使用该候选
// 不再跨模型族或降级到其他 OpenAI 模型计价，避免产生计费口径漂移。
func (s *PricingService) matchOpenAIModel(model string) *LiteLLMModelPricing {
	variants := s.generateOpenAIModelVariants(model, openAIModelDatePattern)

	for _, variant := range variants {
		if pricing, ok := s.pricingData[variant]; ok {
			logger.With(zap.String("component", "service.pricing")).
				Info(fmt.Sprintf("[Pricing] OpenAI normalized pricing matched %s -> %s", model, variant))
			return pricing
		}
	}

	return nil
}

// generateOpenAIModelVariants 生成 OpenAI 模型的回退变体列表
func (s *PricingService) generateOpenAIModelVariants(model string, datePattern *regexp.Regexp) []string {
	seen := make(map[string]bool)
	var variants []string

	addVariant := func(v string) {
		if v != model && !seen[v] {
			seen[v] = true
			variants = append(variants, v)
		}
	}

	// 1. 去掉日期版本号: gpt-5.2-20251222 / gpt-5.2-2025-12-22 -> gpt-5.2
	withoutDate := datePattern.ReplaceAllString(model, "")
	if withoutDate != model {
		addVariant(withoutDate)
	}

	return variants
}

// GetStatus 获取服务状态
func (s *PricingService) GetStatus() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return map[string]any{
		"model_count":  len(s.pricingData),
		"last_updated": s.lastUpdated,
		"local_hash":   s.localHash[:min(8, len(s.localHash))],
	}
}

// ForceUpdate 强制更新
func (s *PricingService) ForceUpdate() error {
	return s.downloadPricingData()
}

// getPricingFilePath 获取价格文件路径
func (s *PricingService) getPricingFilePath() string {
	return filepath.Join(s.cfg.Pricing.DataDir, "model_pricing.json")
}

// getHashFilePath 获取哈希文件路径
func (s *PricingService) getHashFilePath() string {
	return filepath.Join(s.cfg.Pricing.DataDir, "model_pricing.sha256")
}

// isNumeric 检查字符串是否为纯数字
func isNumeric(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
