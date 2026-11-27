package ui

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	mygoui "github.com/egoist/mygo/ui"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/media"
	"tiny-cut/internal/ui/assets"
	"tiny-cut/internal/ui/components"
	"tiny-cut/internal/ui/theme"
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
	thumbs               map[string]*mygoui.Bitmap
	thumbLoading         map[string]bool
	thumbFailed          map[string]bool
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
		thumbs:            make(map[string]*mygoui.Bitmap),
		thumbLoading:      make(map[string]bool),
		thumbFailed:       make(map[string]bool),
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
	s.mu.Lock()
	clear(s.thumbs)
	clear(s.thumbFailed)
	s.mu.Unlock()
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
	clear(s.thumbs)
	clear(s.thumbLoading)
	clear(s.thumbFailed)
	services := s.services
	s.mu.Unlock()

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
	for thumbPath := range s.thumbs {
		if _, ok := activeThumbs[thumbPath]; !ok {
			delete(s.thumbs, thumbPath)
		}
	}
	for thumbPath := range s.thumbFailed {
		if _, ok := activeThumbs[thumbPath]; !ok {
			delete(s.thumbFailed, thumbPath)
		}
	}
	if _, ok := present[s.anchorID]; !ok {
		s.anchorID = ""
	}
	if _, ok := present[s.activeID]; !ok {
		s.activeID = ""
	}
	s.mu.Unlock()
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
	if thumbPath == "" {
		return nil
	}

	s.mu.Lock()
	if bmp, ok := s.thumbs[thumbPath]; ok {
		s.mu.Unlock()
		return bmp
	}
	if s.thumbFailed[thumbPath] || s.thumbLoading[thumbPath] {
		s.mu.Unlock()
		return nil
	}
	s.thumbLoading[thumbPath] = true
	s.mu.Unlock()

	go func() {
		data, err := os.ReadFile(thumbPath)
		var bmp *mygoui.Bitmap
		if err == nil && len(data) > 0 {
			bmp, _ = mygoui.DecodeBitmapScaled(data, 160)
		}

		s.mu.Lock()
		delete(s.thumbLoading, thumbPath)
		if bmp != nil {
			s.thumbs[thumbPath] = bmp
		} else {
			s.thumbFailed[thumbPath] = true
		}
		s.mu.Unlock()

		if bmp != nil {
			services.Invalidate()
		}
	}()

	return nil
}

// RenderMediaBin renders the left media pool sidebar with drop zone, natural-ordered cards,
// health badges, reference counts, and inline diagnostic logs.
func RenderMediaBin(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	workspaceDragOver bool,
	allowShortcuts bool,
) {
	if s == nil {
		return
	}

	services := c.Services()
	s.mu.Lock()
	s.services = services
	confirmOpen := s.confirmOpen
	deleteEnabled := s.deleteEnabled
	hasSelected := len(s.selected) > 0
	busy := len(s.busyStack) > 0
	var busyLabelKey i18n.Key
	if busy {
		busyLabelKey = s.busyStack[len(s.busyStack)-1].labelKey
	}
	s.mu.Unlock()

	if allowShortcuts && deleteEnabled && !confirmOpen && !busy && hasSelected {
		if c.Shortcut(0, mygoui.KeyDelete) || c.Shortcut(0, mygoui.KeyBackspace) {
			s.RequestRemoveSelected()
		}
	}

	var items []media.Asset
	hasMismatch := false
	var prepSummary media.PreprocessSummary
	if s.pool != nil {
		items = s.pool.Snapshot()
		hasMismatch = s.pool.HasSpecMismatch()
		prepSummary = s.pool.PreprocessSummary()
	}

	s.mu.Lock()
	selectedCopy := make(map[string]bool, len(s.selected))
	maps.Copy(selectedCopy, s.selected)
	expandedCopy := make(map[string]bool, len(s.expandedLogs))
	maps.Copy(expandedCopy, s.expandedLogs)
	notice := s.importNotice
	s.mu.Unlock()

	selectedCount := 0
	unusedCount := 0
	pendingCount := 0
	for _, a := range items {
		if selectedCopy[a.ID] {
			selectedCount++
		}
		if a.RefCount == 0 {
			unusedCount++
		}
		if a.Status == media.HealthPending {
			pendingCount++
		}
	}

	root := mygoui.Column(c).
		Fill().
		MinWidth(theme.Spacing.SidebarMinWidth).
		Clip().
		Background(pal.Surface).
		BorderWidth(0, 1, 0, 0).
		BorderColor(pal.Border)

	root.Children(func() {
		renderMediaBinHeader(c, s, pal, lang, len(items), selectedCount, unusedCount, pendingCount, busy, services)
		renderMediaBinBanners(c, s, pal, lang, workspaceDragOver, hasMismatch, prepSummary, notice, services)

		mygoui.Box(c).Key("media-bin-content").FillWidth().Grow(1).Clip().Transition(mediaContentTransition()).Children(func() {
			mygoui.Scroll(c).
				Fill().
				Padding(theme.Spacing.SM).
				Gap(theme.Spacing.SM).
				Children(func() {
					for _, asset := range items {
						renderMediaCard(
							c,
							s,
							pal,
							lang,
							items,
							asset,
							selectedCopy[asset.ID],
							expandedCopy[asset.ID],
							services,
						)
					}
				})

			if len(items) == 0 {
				renderMediaBinEmpty(c, s, pal, lang, services)
			}
		})

		busyLabel := ""
		if busyLabelKey != "" {
			busyLabel = i18n.T(lang, busyLabelKey)
		}
		components.LoadingOverlay(c, pal, busy, busyLabel)
	})
}

func renderMediaBinHeader(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	totalCount int,
	selectedCount int,
	unusedCount int,
	pendingCount int,
	busy bool,
	services mygoui.Services,
) {
	mygoui.Row(c).
		FillWidth().
		Height(theme.Spacing.TitleBarHeight).
		Padding(0, theme.Spacing.MD).
		Gap(theme.Spacing.XS).
		AlignItems(mygoui.Center).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.Border).
		Children(func() {
			mygoui.Row(c).Grow(1).Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinTitle)).
					SingleLine().
					FontSize(theme.Typography.SizeSM).
					FontWeight(theme.Typography.WeightSemibold).
					TextColor(pal.Text)

				if totalCount > 0 {
					mygoui.Row(c).
						Padding(theme.Spacing.CountBadgePadY, theme.Spacing.CountBadgePadX).
						Background(pal.BadgeBg).
						Radius(theme.Radius.Pill).
						Children(func() {
							mygoui.Text(c, fmt.Sprintf("%d", totalCount)).
								Font(theme.Typography.MonoFamily).
								FontFeatures(theme.Typography.TabularNums).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.BadgeText)
						})
				}

				if pendingCount > 0 && !busy {
					components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, i18n.T(lang, i18n.KeyMediaProbing), true)
				}
			})

			if selectedCount > 0 {
				removeLabel := i18n.T(lang, i18n.KeyMediaBinRemove)
				if selectedCount > 1 {
					removeLabel = i18n.Tf(lang, i18n.KeyMediaBinRemoveCount, selectedCount)
				}
				if components.Button(c, pal, removeLabel, components.ButtonOptions{
					Key:      "mb-remove",
					Variant:  components.ButtonGhost,
					Size:     components.ButtonSizeXS,
					Tooltip:  i18n.T(lang, i18n.KeyTooltipMediaRemove),
					Shortcut: "Del",
				}).Clicked() {
					s.RequestRemoveSelected()
				}
			}

			if unusedCount > 0 {
				if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinClearUnused), components.ButtonOptions{
					Key:     "mb-clear-unused",
					Variant: components.ButtonGhost,
					Size:    components.ButtonSizeXS,
					Tooltip: i18n.T(lang, i18n.KeyTooltipMediaClearUnused),
				}).Clicked() {
					s.RequestClearUnused()
				}
			}

			addVariant := components.ButtonDefault
			if totalCount == 0 {
				addVariant = components.ButtonPrimary
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinAdd), components.ButtonOptions{
				Key:     "mb-add",
				Variant: addVariant,
				Size:    components.ButtonSizeXS,
				Tooltip: i18n.T(lang, i18n.KeyTooltipMediaAdd),
			}).Clicked() {
				s.TriggerFilePicker(services)
			}
		})
}

func renderMediaBinBanners(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	dragOver bool,
	hasMismatch bool,
	prep media.PreprocessSummary,
	notice localizedMsg,
	services mygoui.Services,
) {
	if dragOver {
		mygoui.Row(c).
			Key("media-bin-banner-drop").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinDropHint)).
					FontSize(theme.Typography.SizeXS).
					FontWeight(theme.Typography.WeightMedium).
					TextColor(pal.Text)
			})
	}

	if prep.Running > 0 || prep.Queued > 0 {
		step := min(prep.Completed+1, prep.BatchTotal)
		mygoui.Column(c).
			Key("media-bin-banner-prep-active").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Gap(theme.Spacing.XS).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Row(c).
					FillWidth().
					Gap(theme.Spacing.XS).
					AlignItems(mygoui.Center).
					Children(func() {
						components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", false)
						mygoui.Text(c, i18n.Tf(lang, i18n.KeyMediaPreprocessBannerActive, step, prep.BatchTotal)).
							SingleLine().
							FontSize(theme.Typography.SizeXS).
							FontWeight(theme.Typography.WeightMedium).
							TextColor(pal.Text).
							Grow(1)
						if prep.OverallPercent >= 0 {
							mygoui.Text(c, fmt.Sprintf("%5.1f%%", prep.OverallPercent)).
								SingleLine().
								Font(theme.Typography.MonoFamily).
								FontFeatures(theme.Typography.TabularNums).
								FontSize(theme.Typography.SizeXS).
								TextColor(pal.TextMuted)
						}
						if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessCancelAll), components.ButtonOptions{
							Variant: components.ButtonDefault,
							Size:    components.ButtonSize2XS,
						}).Clicked() {
							s.CancelAllPreprocess(services)
						}
					})
				components.ProgressBar(c, pal, "prep-banner-progress", preprocessBarFraction(prep.OverallPercent), theme.Spacing.ProgressBarHeight)
			})
	} else if needCount := prep.NeedsRemux + prep.NeedsTranscode + prep.NeedsUnify; hasMismatch || needCount > 0 {
		bannerText := i18n.T(lang, i18n.KeyMediaPreprocessBanner)
		actionKey := i18n.KeyMediaPreprocessActionAll
		if hasMismatch {
			bannerText = i18n.T(lang, i18n.KeyMediaMismatchBanner)
			if prep.NeedsRemux == 0 && prep.NeedsTranscode == 0 {
				actionKey = i18n.KeyMediaPreprocessActionUnifyAll
			}
		} else if prep.NeedsRemux+prep.NeedsTranscode > 0 {
			bannerText = i18n.Tf(lang, i18n.KeyMediaPreprocessBannerCount, prep.NeedsRemux+prep.NeedsTranscode)
		}

		mygoui.Row(c).
			Key("media-bin-banner-prep-prompt").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Gap(theme.Spacing.XS).
			AlignItems(mygoui.Center).
			Background(pal.SurfaceElevated).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Warning)
				mygoui.Text(c, bannerText).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
				if components.Button(c, pal, i18n.T(lang, actionKey), components.ButtonOptions{
					Variant: components.ButtonPrimary,
					Size:    components.ButtonSize2XS,
				}).Clicked() {
					s.PreprocessAll(services)
				}
			})
	}

	if !notice.empty() {
		mygoui.Row(c).
			Key("media-bin-banner-notice").
			FillWidth().
			Clip().
			Padding(theme.Spacing.XS, theme.Spacing.MD).
			Background(pal.Background).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.Border).
			Transition(mediaBannerTransition()).
			Children(func() {
				mygoui.Text(c, notice.render(lang)).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted).
					Grow(1)
			})
	}
}

func renderMediaBinEmpty(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	services mygoui.Services,
) {
	mygoui.Column(c).
		Key("media-bin-empty").
		Absolute().
		Left(0).
		Top(0).
		Right(0).
		Bottom(0).
		Center().
		Padding(theme.Spacing.LG).
		Transition(mediaEmptyTransition()).
		Children(func() {
			mygoui.Column(c).
				FillWidth().
				Center().
				Padding(theme.Spacing.XL, theme.Spacing.LG).
				Gap(theme.Spacing.SM).
				Background(pal.SurfaceElevated).
				Border(1, pal.Border).
				Radius(theme.Radius.LG).
				Children(func() {
					mygoui.Icon(c, assets.MarkSVG()).
						Size(theme.Spacing.EmptyIconSize, theme.Spacing.EmptyIconSize).
						TextColor(pal.TextMuted)
					mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinEmptyTitle)).
						FontSize(theme.Typography.SizeBase).
						FontWeight(theme.Typography.WeightMedium).
						TextColor(pal.Text)
					mygoui.Text(c, i18n.T(lang, i18n.KeyMediaBinEmptyHint)).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
					if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinAdd), components.ButtonOptions{
						Variant: components.ButtonDefault,
						Size:    components.ButtonSizeSM,
					}).Clicked() {
						s.TriggerFilePicker(services)
					}
				})
		})
}

func renderMediaCard(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	ordered []media.Asset,
	asset media.Asset,
	selected bool,
	logExpanded bool,
	services mygoui.Services,
) {
	bg := pal.SurfaceElevated
	border := pal.Border
	if selected {
		bg = pal.Selection
		border = pal.Focus
	}

	canAddToTimeline := assetEligibleForTimeline(asset)

	card := mygoui.Column(c).
		Key(asset.ID).
		FillWidth().
		Padding(theme.Spacing.SM).
		Gap(theme.Spacing.XS).
		Background(bg).
		Border(1, border).
		Radius(theme.Radius.MD).
		Focusable().
		Cursor(mygoui.CursorPointer).
		Transition(mediaCardTransition())

	if canAddToTimeline {
		card = card.Drag(s.dragPayloadFor(ordered, asset.ID))
	}

	if card.Hovered() && !selected {
		card = card.Background(pal.SurfaceHover)
	}

	childActionClicked := false
	rawLogText := strings.TrimSpace(asset.RawLog)
	if asset.PreprocessState == media.PreprocessFailed && strings.TrimSpace(asset.PreprocessRawLog) != "" {
		rawLogText = strings.TrimSpace(asset.PreprocessRawLog)
	}

	card.Children(func() {
		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			// Thumbnail slot
			bmp := s.getOrLoadThumb(asset.ThumbPath, services)
			mygoui.Box(c).
				Size(theme.Spacing.ThumbWidth, theme.Spacing.ThumbHeight).
				Radius(theme.Radius.SM).
				Background(pal.Background).
				Border(1, pal.Border).
				Clip().
				Center().
				Children(func() {
					if bmp != nil {
						mygoui.Image(c, bmp).Fill().Fit(mygoui.Cover)
					} else {
						mygoui.Icon(c, assets.MarkSVG()).
							Size(theme.Spacing.ThumbIconSize, theme.Spacing.ThumbIconSize).
							TextColor(pal.TextMuted)
					}
				})

			// Metadata & status column
			mygoui.Column(c).Grow(1).Clip().Gap(theme.Spacing.CardInfoGap).Children(func() {
				// Row 1: filename + duration + reference count badge
				mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
					mygoui.Text(c, asset.Name).
						SingleLine().
						TruncateMiddle().
						FontSize(theme.Typography.SizeSM).
						FontWeight(theme.Typography.WeightMedium).
						TextColor(pal.Text).
						Grow(1)

					if asset.Status != media.HealthPending && asset.Status != media.HealthError {
						mygoui.Text(c, media.FormatDuration(asset.Probe.Duration)).
							SingleLine().
							Font(theme.Typography.MonoFamily).
							FontFeatures(theme.Typography.TabularNums).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					}

					if asset.RefCount > 0 {
						mygoui.Row(c).
							Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
							Background(pal.Accent).
							Radius(theme.Radius.Pill).
							Children(func() {
								mygoui.Text(c, i18n.Tf(lang, i18n.KeyMediaRefCount, asset.RefCount)).
									SingleLine().
									Font(theme.Typography.MonoFamily).
									FontFeatures(theme.Typography.TabularNums).
									FontSize(theme.Typography.SizeXS).
									FontWeight(theme.Typography.WeightMedium).
									TextColor(pal.AccentText)
							})
					}

					if canAddToTimeline {
						if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinAddToTimeline), components.ButtonOptions{
							Key:     "mb-add-tl-" + asset.ID,
							Variant: components.ButtonGhost,
							Size:    components.ButtonSize2XS,
							Tooltip: i18n.T(lang, i18n.KeyTooltipMediaAddToTimeline),
						}).Clicked() {
							childActionClicked = true
							s.selectCard(ordered, asset.ID, 0)
							s.triggerAddToTimeline(asset.ID)
						}
					}
				})

				// Row 2: spec summary or probing status
				switch asset.Status {
				case media.HealthPending:
					mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
						probingLabel := i18n.T(lang, i18n.KeyMediaProbing)
						components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, probingLabel, true)
						mygoui.Text(c, probingLabel).
							SingleLine().
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					})
				case media.HealthError:
					mygoui.Text(c, i18n.T(lang, probeErrorKey(asset.ErrKind))).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.Danger)
					if asset.IsMissing() && asset.Path != "" {
						mygoui.Text(c, asset.Path).
							SingleLine().
							TruncateMiddle().
							Font(theme.Typography.MonoFamily).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					}
				default:
					if summary := media.FormatSpecSummary(asset.Probe); summary != "" {
						mygoui.Text(c, summary).
							SingleLine().
							Font(theme.Typography.MonoFamily).
							FontFeatures(theme.Typography.TabularNums).
							FontSize(theme.Typography.SizeXS).
							TextColor(pal.TextMuted)
					}
				}

				// Row 3: health badge, preprocessing progress/actions, or log toggle
				if asset.Status != media.HealthPending {
					renderMediaCardStatusRow(c, s, pal, lang, asset, logExpanded, rawLogText, &childActionClicked, services)
				}
				if asset.PreprocessState == media.PreprocessRunning {
					components.ProgressBar(c, pal, "prep-card-progress-"+asset.ID, preprocessBarFraction(asset.PreprocessPercent), theme.Spacing.ProgressBarHeight)
				}
			})
		})

		showLogDrawer := logExpanded && rawLogText != "" && (asset.Status == media.HealthError || asset.PreprocessState == media.PreprocessFailed)
		if showLogDrawer {
			mygoui.Column(c).
				Key(asset.ID+":log").
				FillWidth().
				Padding(theme.Spacing.SM).
				Background(pal.Background).
				Border(1, pal.Border).
				Radius(theme.Radius.SM).
				Transition(mediaLogTransition()).
				Children(func() {
					mygoui.Text(c, rawLogText).
						Font(theme.Typography.MonoFamily).
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.TextMuted)
				})
		}
	})

	if !childActionClicked {
		if card.DoubleClicked() {
			s.selectCard(ordered, asset.ID, card.ClickModifiers())
			if canAddToTimeline {
				s.triggerAddToTimeline(asset.ID)
			}
		} else if card.Clicked() {
			s.selectCard(ordered, asset.ID, card.ClickModifiers())
			s.triggerAssetActivated(asset.ID)
		}
	}
}

func renderMediaCardStatusRow(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
	asset media.Asset,
	logExpanded bool,
	rawLogText string,
	childActionClicked *bool,
	services mygoui.Services,
) {
	mygoui.Row(c).FillWidth().Gap(theme.Spacing.XS).AlignItems(mygoui.Center).Children(func() {
		switch asset.PreprocessState {
		case media.PreprocessQueued:
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", true)
			mygoui.Text(c, i18n.T(lang, i18n.KeyMediaPreprocessQueued)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.TextMuted).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessCancel), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.CancelPreprocess(asset.ID, services)
			}
			return
		case media.PreprocessRunning:
			stateKey := i18n.KeyMediaPreprocessRemuxing
			if asset.PreprocessMode == media.PreprocessTranscode {
				stateKey = i18n.KeyMediaPreprocessTranscoding
			}
			components.Spinner(c, pal, theme.Spacing.SpinnerSizeSM, "", false)
			mygoui.Text(c, i18n.T(lang, stateKey)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Text).
				Grow(1)
			if asset.PreprocessPercent >= 0 {
				mygoui.Text(c, fmt.Sprintf("%5.1f%%", asset.PreprocessPercent)).
					SingleLine().
					Font(theme.Typography.MonoFamily).
					FontFeatures(theme.Typography.TabularNums).
					FontSize(theme.Typography.SizeXS).
					TextColor(pal.TextMuted)
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessCancel), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.CancelPreprocess(asset.ID, services)
			}
			return
		case media.PreprocessFailed:
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Danger)
			mygoui.Text(c, i18n.T(lang, i18n.KeyMediaPreprocessFailed)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				TextColor(pal.Danger).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaPreprocessRetry), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.PreprocessAsset(asset.ID, services)
			}
			if rawLogText != "" {
				toggleKey := i18n.KeyMediaShowLog
				if logExpanded {
					toggleKey = i18n.KeyMediaHideLog
				}
				if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
					Variant: components.ButtonGhost,
					Size:    components.ButtonSize2XS,
				}).Clicked() {
					*childActionClicked = true
					s.toggleLog(asset.ID)
				}
			}
			return
		}

		if asset.IsMissing() {
			mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(pal.Danger)
			mygoui.Text(c, i18n.T(lang, i18n.KeyMediaMissingBadge)).
				SingleLine().
				FontSize(theme.Typography.SizeXS).
				FontWeight(theme.Typography.WeightMedium).
				TextColor(pal.Danger).
				Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaRelocate), components.ButtonOptions{
				Key:     "mb-relocate-" + asset.ID,
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
				Tooltip: i18n.T(lang, i18n.KeyTooltipMediaRelocate),
			}).Clicked() {
				*childActionClicked = true
				s.triggerRelocateRequest(asset.ID)
			}
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaBinRemove), components.ButtonOptions{
				Key:     "mb-missing-remove-" + asset.ID,
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
				Tooltip: i18n.T(lang, i18n.KeyTooltipMediaRemove),
			}).Clicked() {
				*childActionClicked = true
				s.removeIDs([]string{asset.ID})
			}
			return
		}

		dotColor, labelKey := healthBadgeSpec(pal, asset.Status)
		mygoui.Box(c).Size(theme.Spacing.StatusDotSize, theme.Spacing.StatusDotSize).Radius(theme.Radius.Pill).Background(dotColor)
		mygoui.Text(c, i18n.T(lang, labelKey)).
			SingleLine().
			FontSize(theme.Typography.SizeXS).
			TextColor(pal.TextMuted).
			Grow(1)

		if asset.SpecMismatch && asset.Status != media.HealthError {
			mygoui.Row(c).
				Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
				Background(pal.BadgeBg).
				Radius(theme.Radius.SM).
				Children(func() {
					mygoui.Text(c, i18n.T(lang, i18n.KeyMediaSpecMismatch)).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.BadgeText)
				})
		}

		if asset.PreprocessState == media.PreprocessDone && asset.PreprocessedPath != "" {
			doneKey := i18n.KeyMediaPreprocessDoneCFR
			if asset.PreprocessMode == media.PreprocessRemux {
				doneKey = i18n.KeyMediaPreprocessDoneRemux
			}
			mygoui.Row(c).
				Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
				Background(pal.BadgeBg).
				Radius(theme.Radius.SM).
				Children(func() {
					mygoui.Text(c, i18n.T(lang, doneKey)).
						SingleLine().
						FontSize(theme.Typography.SizeXS).
						TextColor(pal.BadgeText)
				})
		}

		if actionKey, ok := cardPreprocessActionKey(asset); ok {
			if components.Button(c, pal, i18n.T(lang, actionKey), components.ButtonOptions{
				Key:     "mb-prep-" + asset.ID,
				Variant: components.ButtonDefault,
				Size:    components.ButtonSize2XS,
				Tooltip: i18n.T(lang, cardPreprocessTooltipKey(actionKey)),
			}).Clicked() {
				*childActionClicked = true
				s.PreprocessAsset(asset.ID, services)
			}
		}

		if asset.Status == media.HealthError && rawLogText != "" {
			toggleKey := i18n.KeyMediaShowLog
			if logExpanded {
				toggleKey = i18n.KeyMediaHideLog
			}
			if components.Button(c, pal, i18n.T(lang, toggleKey), components.ButtonOptions{
				Variant: components.ButtonGhost,
				Size:    components.ButtonSize2XS,
			}).Clicked() {
				*childActionClicked = true
				s.toggleLog(asset.ID)
			}
		}
	})
}

func preprocessBarFraction(percent float64) float64 {
	if percent < 0 {
		return -1
	}
	return percent / 100
}

func cardPreprocessActionKey(asset media.Asset) (i18n.Key, bool) {
	switch asset.Status {
	case media.HealthRemux:
		return i18n.KeyMediaPreprocessActionRemux, true
	case media.HealthTranscode:
		return i18n.KeyMediaPreprocessActionCFR, true
	case media.HealthNative:
		if asset.NeedsUnify {
			return i18n.KeyMediaPreprocessActionUnify, true
		}
	}
	return "", false
}

func cardPreprocessTooltipKey(actionKey i18n.Key) i18n.Key {
	switch actionKey {
	case i18n.KeyMediaPreprocessActionRemux:
		return i18n.KeyTooltipMediaPreprocessRemux
	case i18n.KeyMediaPreprocessActionCFR:
		return i18n.KeyTooltipMediaPreprocessCFR
	default:
		return i18n.KeyTooltipMediaPreprocessUnify
	}
}

func mediaCardTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration:     theme.Motion.Smooth,
		Ease:         mygoui.EaseOut,
		Position:     true,
		Colors:       true,
		Enter:        &mygoui.Motion{Y: -6, Scale: 0.98, Opacity: 0},
		ExitDuration: theme.Motion.Standard,
		ExitEase:     mygoui.EaseOut,
		Exit:         &mygoui.Motion{X: -18, Scale: 0.96, Opacity: 0, Collapse: true},
	}
}

func mediaEmptyTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration:     theme.Motion.Standard,
		Ease:         mygoui.EaseOut,
		Enter:        &mygoui.Motion{Scale: 0.98, Opacity: 0},
		ExitDuration: theme.Motion.Fast,
		ExitEase:     mygoui.EaseOut,
		Exit:         &mygoui.Motion{Scale: 0.98, Opacity: 0},
	}
}

func mediaLogTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration: theme.Motion.Fast,
		Ease:     mygoui.EaseOut,
		Enter:    &mygoui.Motion{Collapse: true, Opacity: 0},
		Exit:     &mygoui.Motion{Collapse: true, Opacity: 0},
	}
}

func mediaBannerTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration:     theme.Motion.Standard,
		Ease:         mygoui.EaseOut,
		Enter:        &mygoui.Motion{Collapse: true, Opacity: 0, Y: -4},
		ExitDuration: theme.Motion.Fast,
		ExitEase:     mygoui.EaseOut,
		Exit:         &mygoui.Motion{Collapse: true, Opacity: 0, Y: -4},
	}
}

func mediaContentTransition() mygoui.ElementTransition {
	return mygoui.ElementTransition{
		Duration: theme.Motion.Standard,
		Ease:     mygoui.EaseOut,
		Position: true,
		Size:     true,
	}
}

func renderMediaConfirmModal(
	c *mygoui.Context,
	s *MediaBinState,
	pal theme.Palette,
	lang i18n.Language,
) {
	if s == nil {
		return
	}

	s.mu.Lock()
	open := s.confirmOpen
	kind := s.confirmKind
	items := append([]removeConfirmItem(nil), s.pendingRemoveItems...)
	refAssets := s.pendingRefAssetCount
	refTotal := s.pendingRefTotal
	s.mu.Unlock()

	titleKey, bodyText, actionKey := confirmModalCopy(lang, kind, len(items), refAssets, refTotal)

	if !open {
		// Keep modal animation anchor mounted so close transition completes smoothly.
		components.Modal(c, pal, &open, components.ModalOptions{
			Title:      i18n.T(lang, titleKey),
			CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		}, nil)
		return
	}

	wasOpen := open
	components.Modal(c, pal, &open, components.ModalOptions{
		Title:      i18n.T(lang, titleKey),
		CloseLabel: i18n.T(lang, i18n.KeySettingsClose),
		MaxWidth:   theme.Spacing.CardMaxWidth,
	}, func() {
		mygoui.Text(c, bodyText).
			FontSize(theme.Typography.SizeBase).
			TextColor(pal.TextMuted)

		if len(items) > 0 {
			mygoui.Scroll(c).
				FillWidth().
				MaxHeight(theme.Spacing.ConfirmListMaxHeight).
				Padding(theme.Spacing.SM).
				Gap(theme.Spacing.XS).
				Background(pal.Background).
				Border(1, pal.Border).
				Radius(theme.Radius.MD).
				Children(func() {
					for _, item := range items {
						mygoui.Row(c).
							FillWidth().
							Gap(theme.Spacing.XS).
							AlignItems(mygoui.Center).
							Children(func() {
								mygoui.Text(c, item.Name).
									SingleLine().
									TruncateMiddle().
									FontSize(theme.Typography.SizeSM).
									TextColor(pal.Text).
									Grow(1)

								if item.HasDuration {
									mygoui.Text(c, media.FormatDuration(item.Duration)).
										SingleLine().
										Font(theme.Typography.MonoFamily).
										FontFeatures(theme.Typography.TabularNums).
										FontSize(theme.Typography.SizeXS).
										TextColor(pal.TextMuted)
								}

								if item.RefCount > 0 {
									mygoui.Row(c).
										Padding(theme.Spacing.BadgePadY, theme.Spacing.BadgePadX).
										Background(pal.Accent).
										Radius(theme.Radius.Pill).
										Children(func() {
											mygoui.Text(c, i18n.Tf(lang, i18n.KeyMediaRefCount, item.RefCount)).
												SingleLine().
												Font(theme.Typography.MonoFamily).
												FontFeatures(theme.Typography.TabularNums).
												FontSize(theme.Typography.SizeXS).
												FontWeight(theme.Typography.WeightMedium).
												TextColor(pal.AccentText)
										})
								}
							})
					}
				})
		}

		mygoui.Row(c).FillWidth().Gap(theme.Spacing.SM).AlignItems(mygoui.Center).Children(func() {
			mygoui.Box(c).Grow(1)
			if components.Button(c, pal, i18n.T(lang, i18n.KeyMediaConfirmCancel), components.ButtonOptions{
				Variant: components.ButtonDefault,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.CancelRemove()
			}
			if components.Button(c, pal, i18n.T(lang, actionKey), components.ButtonOptions{
				Variant: components.ButtonPrimary,
				Size:    components.ButtonSizeSM,
			}).Clicked() {
				s.ConfirmRemove()
			}
		})
	})

	if wasOpen && !open {
		s.CancelRemove()
	}
}

func confirmModalCopy(
	lang i18n.Language,
	kind removeConfirmKind,
	itemCount int,
	refAssets int,
	refTotal int,
) (titleKey i18n.Key, body string, actionKey i18n.Key) {
	switch kind {
	case confirmClearUnused:
		return i18n.KeyMediaConfirmClearUnusedTitle,
			i18n.Tf(lang, i18n.KeyMediaConfirmClearUnusedBody, itemCount),
			i18n.KeyMediaConfirmClearUnusedAction
	case confirmRemoveMultiple:
		if refAssets > 0 {
			return i18n.KeyMediaConfirmRemoveMultiTitle,
				i18n.Tf(lang, i18n.KeyMediaConfirmRemoveMultiRef, itemCount, refAssets, refTotal),
				i18n.KeyMediaConfirmRemoveAction
		}
		return i18n.KeyMediaConfirmRemoveMultiTitle,
			i18n.Tf(lang, i18n.KeyMediaConfirmRemoveMultiBody, itemCount),
			i18n.KeyMediaConfirmRemoveAction
	default:
		return i18n.KeyMediaConfirmRemoveTitle,
			i18n.Tf(lang, i18n.KeyMediaConfirmRemoveBody, refAssets, refTotal),
			i18n.KeyMediaConfirmRemoveAction
	}
}

func healthBadgeSpec(pal theme.Palette, status media.HealthStatus) (mygoui.Color, i18n.Key) {
	switch status {
	case media.HealthNative:
		return pal.Success, i18n.KeyMediaHealthNative
	case media.HealthRemux:
		return pal.Warning, i18n.KeyMediaHealthRemux
	case media.HealthTranscode:
		return pal.Warning, i18n.KeyMediaHealthTranscode
	case media.HealthError:
		return pal.Danger, i18n.KeyMediaHealthError
	default:
		return pal.TextMuted, i18n.KeyMediaProbing
	}
}

func probeErrorKey(kind media.ProbeErrorKind) i18n.Key {
	switch kind {
	case media.ProbeErrFileNotFound:
		return i18n.KeyMediaErrFileNotFound
	case media.ProbeErrNotVideo:
		return i18n.KeyMediaErrNotVideo
	case media.ProbeErrCorruptOrUnsupported:
		return i18n.KeyMediaErrCorrupt
	case media.ProbeErrTimeout:
		return i18n.KeyMediaErrTimeout
	default:
		return i18n.KeyMediaErrExec
	}
}
