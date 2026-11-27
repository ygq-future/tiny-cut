package ui

import (
	"maps"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
)

// MediaBinConfig configures callbacks for MediaBinState.
type MediaBinConfig struct {
	Pool              *media.Pool
	PickFiles         func() ([]string, error)
	OnAddToTimeline   func(assetID string)
	OnAssetsRemoved   func(assetIDs []string)
	OnRemoveRequest   func(ids []string)
	OnRelocateRequest func(assetID string)
	OnAssetsImported  func(summary media.ImportSummary)
	OnAssetActivated  func(assetID string)
}

type removeConfirmKind uint8

const (
	confirmRemoveReferenced removeConfirmKind = iota
	confirmRemoveMultiple
	confirmClearUnused
)

type removeConfirmItem struct {
	ID          string
	Name        string
	Duration    time.Duration
	HasDuration bool
	RefCount    int
}

type busyEntry struct {
	id       uint64
	labelKey i18n.Key
}

// MediaBinState holds interactive selection, error log expansion, confirmation modal,
// scoped loading stack, and off-thread thumbnail bitmap caches for the left media pool.
type MediaBinState struct {
	pool                 *media.Pool
	pickFiles            func() ([]string, error)
	onAddToTimeline      func(assetID string)
	onAssetsRemoved      func(assetIDs []string)
	onRemoveRequest      func(ids []string)
	onRelocateRequest    func(assetID string)
	onAssetsImported     func(summary media.ImportSummary)
	onAssetActivated     func(assetID string)
	mu                   sync.Mutex
	selected             map[string]bool
	anchorID             string
	activeID             string
	expandedLogs         map[string]bool
	confirmOpen          bool
	confirmKind          removeConfirmKind
	pendingRemoveItems   []removeConfirmItem
	pendingRefAssetCount int
	pendingRefTotal      int
	deleteEnabled        bool
	busyStack            []busyEntry
	nextBusyID           uint64
	importNotice         localizedMsg
	thumbCache           *asyncBitmapCache
	services             mygoui.Services
}

// NewMediaBinState creates a MediaBinState bound to cfg.Pool.
func NewMediaBinState(cfg MediaBinConfig) *MediaBinState {
	return &MediaBinState{
		pool:              cfg.Pool,
		pickFiles:         cfg.PickFiles,
		onAddToTimeline:   cfg.OnAddToTimeline,
		onAssetsRemoved:   cfg.OnAssetsRemoved,
		onRemoveRequest:   cfg.OnRemoveRequest,
		onRelocateRequest: cfg.OnRelocateRequest,
		onAssetsImported:  cfg.OnAssetsImported,
		onAssetActivated:  cfg.OnAssetActivated,
		deleteEnabled:     true,
		selected:          make(map[string]bool),
		expandedLogs:      make(map[string]bool),
		thumbCache: newAsyncBitmapCache(asyncBitmapCacheOptions{
			MaxConcurrent: 4,
			Decode: func(data []byte) (*mygoui.Bitmap, error) {
				return mygoui.DecodeBitmapScaled(data, 160)
			},
		}),
	}
}

// ConfirmOpen reports whether the referenced-asset removal modal is currently visible.
func (s *MediaBinState) ConfirmOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.confirmOpen
}

// SetDeleteEnabled enables or disables the Delete/Backspace removal shortcut in the media bin.
func (s *MediaBinState) SetDeleteEnabled(enabled bool) {
	s.mu.Lock()
	s.deleteEnabled = enabled
	s.mu.Unlock()
}

// BeginBusy marks the left media bin as running a scoped blocking operation with labelKey
// and returns an idempotent release function. Concurrent callers nest cleanly via a stack.
func (s *MediaBinState) BeginBusy(labelKey i18n.Key) func() {
	if labelKey == "" {
		labelKey = i18n.KeyMediaBinLoadingDefault
	}
	s.mu.Lock()
	s.nextBusyID++
	id := s.nextBusyID
	s.busyStack = append(s.busyStack, busyEntry{id: id, labelKey: labelKey})
	services := s.services
	s.mu.Unlock()
	services.Invalidate()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			for i, entry := range s.busyStack {
				if entry.id == id {
					s.busyStack = append(s.busyStack[:i], s.busyStack[i+1:]...)
					break
				}
			}
			svc := s.services
			s.mu.Unlock()
			svc.Invalidate()
		})
	}
}

// Busy reports whether the left media bin currently has any active scoped blocking operation.
func (s *MediaBinState) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.busyStack) > 0
}

// BusyLabelKey returns the localized label key for the active scoped loading indicator.
func (s *MediaBinState) BusyLabelKey() i18n.Key {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.busyStack) == 0 {
		return ""
	}
	return s.busyStack[len(s.busyStack)-1].labelKey
}

// ResetThumbCache clears decoded and failed thumbnail entries (e.g. after clearing disk cache).
func (s *MediaBinState) ResetThumbCache() {
	if s == nil || s.thumbCache == nil {
		return
	}
	s.thumbCache.Reset()
}

// Close waits for any in-flight thumbnail decoding workers to finish cleanly.
func (s *MediaBinState) Close() {
	if s == nil || s.thumbCache == nil {
		return
	}
	s.thumbCache.Close()
}

// PreprocessAsset starts background preprocessing for a single asset.
func (s *MediaBinState) PreprocessAsset(assetID string, services mygoui.Services) bool {
	if s.pool == nil || assetID == "" {
		return false
	}
	ok := s.pool.PreprocessAsset(assetID)
	services.Invalidate()
	return ok
}

// PreprocessAll queues background preprocessing for all assets that need remuxing,
// CFR conversion, or spec unification.
func (s *MediaBinState) PreprocessAll(services mygoui.Services) int {
	if s.pool == nil {
		return 0
	}
	n := s.pool.PreprocessAll()
	services.Invalidate()
	return n
}

// CancelPreprocess cancels queued or running preprocessing for assetID.
func (s *MediaBinState) CancelPreprocess(assetID string, services mygoui.Services) bool {
	if s.pool == nil || assetID == "" {
		return false
	}
	ok := s.pool.CancelPreprocess(assetID)
	if ok {
		s.mu.Lock()
		s.importNotice = localizedMsg{key: i18n.KeyMediaPreprocessCanceledNotice}
		s.mu.Unlock()
	}
	services.Invalidate()
	return ok
}

// CancelAllPreprocess cancels all queued and running preprocessing jobs.
func (s *MediaBinState) CancelAllPreprocess(services mygoui.Services) int {
	if s.pool == nil {
		return 0
	}
	n := s.pool.CancelAllPreprocess()
	if n > 0 {
		s.mu.Lock()
		s.importNotice = localizedMsg{key: i18n.KeyMediaPreprocessCanceledNotice}
		s.mu.Unlock()
	}
	services.Invalidate()
	return n
}

// SetPickFiles updates the file picker callback (used after window creation).
func (s *MediaBinState) SetPickFiles(fn func() ([]string, error)) {
	s.mu.Lock()
	s.pickFiles = fn
	s.mu.Unlock()
}

// ImportPaths imports files/folders synchronously and records non-blocking import feedback.
func (s *MediaBinState) ImportPaths(paths []string, services mygoui.Services) media.ImportSummary {
	if s.pool == nil || len(paths) == 0 {
		return media.ImportSummary{}
	}
	summary := s.pool.AddPaths(paths)
	s.applyImportSummary(summary, services)
	return summary
}

// ImportPathsAsync scans and imports files/folders off the UI thread so large drops never stall frames.
func (s *MediaBinState) ImportPathsAsync(paths []string, services mygoui.Services) {
	if s.pool == nil || len(paths) == 0 {
		return
	}
	done := s.BeginBusy(i18n.KeyMediaBinLoadingImport)
	s.pool.ImportAsync(paths, func(summary media.ImportSummary) {
		done()
		s.applyImportSummary(summary, services)
	})
}

func (s *MediaBinState) applyImportSummary(summary media.ImportSummary, services mygoui.Services) {
	s.mu.Lock()
	onImported := s.onAssetsImported
	switch {
	case summary.Added > 0:
		s.importNotice = localizedMsg{key: i18n.KeyMediaImportSummary, args: []any{summary.Added}}
		if len(summary.AddedIDs) > 0 && s.activeID == "" {
			s.activeID = summary.AddedIDs[0]
			s.selected[summary.AddedIDs[0]] = true
			s.anchorID = summary.AddedIDs[0]
		}
	case summary.SkippedDuplicate > 0:
		s.importNotice = localizedMsg{key: i18n.KeyMediaImportSkippedDup, args: []any{summary.SkippedDuplicate}}
	case summary.IgnoredNonVideo > 0:
		s.importNotice = localizedMsg{key: i18n.KeyMediaImportIgnored, args: []any{summary.IgnoredNonVideo}}
	}
	s.mu.Unlock()

	if summary.Added > 0 && onImported != nil {
		onImported(summary)
	}
	services.Invalidate()
}

// TriggerFilePicker opens the native file picker asynchronously and imports selected paths.
func (s *MediaBinState) TriggerFilePicker(services mygoui.Services) {
	s.mu.Lock()
	picker := s.pickFiles
	s.mu.Unlock()
	if picker == nil {
		return
	}

	go func() {
		paths, err := picker()
		if err != nil || len(paths) == 0 {
			return
		}
		done := s.BeginBusy(i18n.KeyMediaBinLoadingImport)
		defer done()
		s.ImportPaths(paths, services)
	}()
}

// SelectedIDs returns the currently selected asset IDs in pool display order.
func (s *MediaBinState) SelectedIDs() []string {
	if s.pool == nil {
		return nil
	}
	all := s.pool.Snapshot()
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]string, 0, len(s.selected))
	for _, a := range all {
		if s.selected[a.ID] {
			out = append(out, a.ID)
		}
	}
	return out
}

// ActiveAsset returns the currently focused/selected asset for preview, if any.
func (s *MediaBinState) ActiveAsset() (media.Asset, bool) {
	if s.pool == nil {
		return media.Asset{}, false
	}
	s.mu.Lock()
	id := s.activeID
	s.mu.Unlock()
	if id == "" {
		return media.Asset{}, false
	}
	return s.pool.AssetByID(id)
}

// SelectionSnapshot returns a thread-safe snapshot of selected asset IDs and the active asset ID.
func (s *MediaBinState) SelectionSnapshot() (selectedIDs []string, activeID string) {
	selectedIDs = s.SelectedIDs()
	s.mu.Lock()
	activeID = s.activeID
	s.mu.Unlock()
	return selectedIDs, activeID
}

// RestoreSelection restores selected and active asset IDs for assets still present in the pool.
func (s *MediaBinState) RestoreSelection(selectedIDs []string, activeID string) {
	present := make(map[string]struct{})
	if s.pool != nil {
		for _, a := range s.pool.Snapshot() {
			present[a.ID] = struct{}{}
		}
	}

	s.mu.Lock()
	clear(s.selected)
	var lastSelected string
	for _, id := range selectedIDs {
		if _, ok := present[id]; ok {
			s.selected[id] = true
			lastSelected = id
		}
	}
	if _, ok := present[activeID]; ok {
		s.activeID = activeID
	} else {
		s.activeID = ""
	}
	if s.activeID != "" {
		s.anchorID = s.activeID
	} else {
		s.anchorID = lastSelected
	}
	services := s.services
	s.mu.Unlock()

	services.Invalidate()
}

// PendingRemoveIDs returns the asset IDs currently awaiting confirmation in the removal modal.
func (s *MediaBinState) PendingRemoveIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.pendingRemoveItems))
	for i, item := range s.pendingRemoveItems {
		out[i] = item.ID
	}
	return out
}

// RequestRemoveSelected removes a single unreferenced asset immediately, or opens a
// confirmation modal listing items to remove when multiple assets are selected or any
// selected asset is referenced on the timeline.
func (s *MediaBinState) RequestRemoveSelected() {
	ids := s.SelectedIDs()
	if len(ids) == 0 || s.pool == nil {
		return
	}

	items := s.buildConfirmItems(ids)
	if len(items) == 0 {
		return
	}

	refIDs, totalRefs := s.pool.HasReferenced(ids)
	if len(items) == 1 && len(refIDs) == 0 {
		s.removeIDs(ids)
		s.mu.Lock()
		services := s.services
		s.mu.Unlock()
		services.Invalidate()
		return
	}

	kind := confirmRemoveReferenced
	if len(items) > 1 {
		kind = confirmRemoveMultiple
	}

	s.mu.Lock()
	s.confirmKind = kind
	s.pendingRemoveItems = items
	s.pendingRefAssetCount = len(refIDs)
	s.pendingRefTotal = totalRefs
	s.confirmOpen = true
	services := s.services
	s.mu.Unlock()

	services.Invalidate()
}

// RequestClearUnused opens a confirmation modal listing all unreferenced assets to be cleared.
func (s *MediaBinState) RequestClearUnused() {
	if s.pool == nil {
		return
	}
	all := s.pool.Snapshot()
	var unusedIDs []string
	for _, a := range all {
		if a.RefCount == 0 {
			unusedIDs = append(unusedIDs, a.ID)
		}
	}
	items := s.buildConfirmItems(unusedIDs)
	if len(items) == 0 {
		return
	}

	s.mu.Lock()
	s.confirmKind = confirmClearUnused
	s.pendingRemoveItems = items
	s.pendingRefAssetCount = 0
	s.pendingRefTotal = 0
	s.confirmOpen = true
	services := s.services
	s.mu.Unlock()

	services.Invalidate()
}

func (s *MediaBinState) buildConfirmItems(ids []string) []removeConfirmItem {
	if s.pool == nil || len(ids) == 0 {
		return nil
	}
	target := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		target[id] = struct{}{}
	}
	all := s.pool.Snapshot()
	items := make([]removeConfirmItem, 0, len(ids))
	for _, a := range all {
		if _, ok := target[a.ID]; !ok {
			continue
		}
		items = append(items, removeConfirmItem{
			ID:          a.ID,
			Name:        a.Name,
			Duration:    a.Probe.Duration,
			HasDuration: a.Status != media.HealthPending && a.Status != media.HealthError && a.Probe.Duration > 0,
			RefCount:    a.RefCount,
		})
	}
	return items
}

// ConfirmRemove executes the pending removal and closes the confirmation modal.
func (s *MediaBinState) ConfirmRemove() {
	s.mu.Lock()
	ids := make([]string, len(s.pendingRemoveItems))
	for i, item := range s.pendingRemoveItems {
		ids[i] = item.ID
	}
	s.pendingRemoveItems = nil
	s.pendingRefAssetCount = 0
	s.pendingRefTotal = 0
	s.confirmKind = confirmRemoveReferenced
	s.confirmOpen = false
	services := s.services
	s.mu.Unlock()

	if len(ids) > 0 {
		s.removeIDs(ids)
	}
	services.Invalidate()
}

// CancelRemove dismisses the removal confirmation modal without modifying the pool.
func (s *MediaBinState) CancelRemove() {
	s.mu.Lock()
	s.pendingRemoveItems = nil
	s.pendingRefAssetCount = 0
	s.pendingRefTotal = 0
	s.confirmKind = confirmRemoveReferenced
	s.confirmOpen = false
	services := s.services
	s.mu.Unlock()

	services.Invalidate()
}

func (s *MediaBinState) removeIDs(ids []string) {
	if s.pool == nil || len(ids) == 0 {
		return
	}
	s.mu.Lock()
	onReq := s.onRemoveRequest
	s.mu.Unlock()
	if onReq != nil {
		onReq(ids)
		return
	}
	s.pool.Remove(ids)
	s.pruneUIState()
	s.mu.Lock()
	onRemoved := s.onAssetsRemoved
	s.mu.Unlock()
	if onRemoved != nil {
		onRemoved(ids)
	}
}

func (s *MediaBinState) triggerAddToTimeline(assetID string) {
	s.mu.Lock()
	fn := s.onAddToTimeline
	s.mu.Unlock()
	if fn != nil {
		fn(assetID)
	}
}

func (s *MediaBinState) triggerAssetActivated(assetID string) {
	s.mu.Lock()
	fn := s.onAssetActivated
	s.mu.Unlock()
	if fn != nil {
		fn(assetID)
	}
}

func (s *MediaBinState) dragPayloadFor(ordered []media.Asset, assetID string) mediaDragPayload {
	s.mu.Lock()
	isSelected := s.selected[assetID]
	selectedCopy := make(map[string]bool, len(s.selected))
	maps.Copy(selectedCopy, s.selected)
	s.mu.Unlock()

	if isSelected && len(selectedCopy) > 1 {
		ids := make([]string, 0, len(selectedCopy))
		for _, a := range ordered {
			if selectedCopy[a.ID] && assetEligibleForTimeline(a) {
				ids = append(ids, a.ID)
			}
		}
		if len(ids) > 0 {
			return mediaDragPayload{AssetIDs: ids}
		}
	}
	return mediaDragPayload{AssetIDs: []string{assetID}}
}

// ResetUIState clears selection, notices, modals, expanded logs, and cached thumbnails.
func (s *MediaBinState) ResetUIState() {
	s.mu.Lock()
	clear(s.selected)
	s.anchorID = ""
	s.activeID = ""
	clear(s.expandedLogs)
	s.confirmOpen = false
	s.pendingRemoveItems = nil
	s.pendingRefAssetCount = 0
	s.pendingRefTotal = 0
	s.importNotice = localizedMsg{}
	services := s.services
	s.mu.Unlock()

	if s.thumbCache != nil {
		s.thumbCache.Reset()
	}
	services.Invalidate()
}

// PruneUIState removes stale selection, log expansion, and thumbnail cache entries
// for assets no longer in the pool.
func (s *MediaBinState) PruneUIState() {
	s.pruneUIState()
}

func (s *MediaBinState) triggerRelocateRequest(assetID string) {
	s.mu.Lock()
	fn := s.onRelocateRequest
	s.mu.Unlock()
	if fn != nil && assetID != "" {
		fn(assetID)
	}
}

func (s *MediaBinState) pruneUIState() {
	if s.pool == nil {
		return
	}
	all := s.pool.Snapshot()
	present := make(map[string]struct{}, len(all))
	activeThumbs := make(map[string]struct{}, len(all))
	for _, a := range all {
		present[a.ID] = struct{}{}
		if a.ThumbPath != "" {
			activeThumbs[a.ThumbPath] = struct{}{}
		}
	}

	s.mu.Lock()
	for id := range s.selected {
		if _, ok := present[id]; !ok {
			delete(s.selected, id)
		}
	}
	for id := range s.expandedLogs {
		if _, ok := present[id]; !ok {
			delete(s.expandedLogs, id)
		}
	}
	if _, ok := present[s.anchorID]; !ok {
		s.anchorID = ""
	}
	if _, ok := present[s.activeID]; !ok {
		s.activeID = ""
	}
	s.mu.Unlock()

	if s.thumbCache != nil {
		s.thumbCache.Prune(func(thumbPath string) bool {
			_, ok := activeThumbs[thumbPath]
			return ok
		})
	}
}

func (s *MediaBinState) selectCard(ordered []media.Asset, id string, mods mygoui.Modifiers) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case mods&mygoui.Shift != 0 && s.anchorID != "":
		anchorIdx, targetIdx := -1, -1
		for i, a := range ordered {
			if a.ID == s.anchorID {
				anchorIdx = i
			}
			if a.ID == id {
				targetIdx = i
			}
		}
		if anchorIdx >= 0 && targetIdx >= 0 {
			if mods&mygoui.Ctrl == 0 {
				clear(s.selected)
			}
			lo, hi := min(anchorIdx, targetIdx), max(anchorIdx, targetIdx)
			for i := lo; i <= hi; i++ {
				s.selected[ordered[i].ID] = true
			}
			s.activeID = id
			return
		}
		fallthrough
	case mods&mygoui.Ctrl != 0:
		if s.selected[id] {
			delete(s.selected, id)
			if s.activeID == id {
				s.activeID = ""
			}
		} else {
			s.selected[id] = true
			s.activeID = id
		}
		s.anchorID = id
	default:
		clear(s.selected)
		s.selected[id] = true
		s.anchorID = id
		s.activeID = id
	}
}

func (s *MediaBinState) toggleLog(id string) {
	s.mu.Lock()
	s.expandedLogs[id] = !s.expandedLogs[id]
	s.mu.Unlock()
}

func (s *MediaBinState) getOrLoadThumb(thumbPath string, services mygoui.Services) *mygoui.Bitmap {
	if s == nil || s.thumbCache == nil {
		return nil
	}
	bmp, _ := s.thumbCache.GetOrDecode(thumbPath, services)
	return bmp
}

type mediaBinRenderSnapshot struct {
	confirmOpen   bool
	deleteEnabled bool
	hasSelected   bool
	busy          bool
	busyLabelKey  i18n.Key
	selected      map[string]bool
	expandedLogs  map[string]bool
	notice        localizedMsg
}

func (s *MediaBinState) renderSnapshot(services mygoui.Services) mediaBinRenderSnapshot {
	s.mu.Lock()
	s.services = services
	var busyLabelKey i18n.Key
	if len(s.busyStack) > 0 {
		busyLabelKey = s.busyStack[len(s.busyStack)-1].labelKey
	}
	selectedCopy := make(map[string]bool, len(s.selected))
	maps.Copy(selectedCopy, s.selected)
	expandedCopy := make(map[string]bool, len(s.expandedLogs))
	maps.Copy(expandedCopy, s.expandedLogs)
	snap := mediaBinRenderSnapshot{
		confirmOpen:   s.confirmOpen,
		deleteEnabled: s.deleteEnabled,
		hasSelected:   len(s.selected) > 0,
		busy:          len(s.busyStack) > 0,
		busyLabelKey:  busyLabelKey,
		selected:      selectedCopy,
		expandedLogs:  expandedCopy,
		notice:        s.importNotice,
	}
	s.mu.Unlock()
	return snap
}

type mediaConfirmModalSnapshot struct {
	open      bool
	kind      removeConfirmKind
	items     []removeConfirmItem
	refAssets int
	refTotal  int
}

func (s *MediaBinState) confirmModalSnapshot() mediaConfirmModalSnapshot {
	s.mu.Lock()
	snap := mediaConfirmModalSnapshot{
		open:      s.confirmOpen,
		kind:      s.confirmKind,
		items:     append([]removeConfirmItem(nil), s.pendingRemoveItems...),
		refAssets: s.pendingRefAssetCount,
		refTotal:  s.pendingRefTotal,
	}
	s.mu.Unlock()
	return snap
}
