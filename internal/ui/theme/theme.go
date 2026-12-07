package theme

import (
	"strings"
	"time"

	mygoui "github.com/egoist/mygo/ui"
)

// Mode selects the color theme preference.
type Mode string

const (
	ModeSystem Mode = "system"
	ModeDark   Mode = "dark"
	ModeLight  Mode = "light"
)

// WindowBackgroundCSS is the initial window background before the first frame paints.
const WindowBackgroundCSS = "light-dark(#ffffff, #09090b)"

// Palette holds all semantic colors for a resolved light or dark theme.
// All primary highlights, accents, focus rings, and selections are strictly
// monochrome (shadcn-style black/white/neutral zinc).
type Palette struct {
	Dark                        bool
	Background                  mygoui.Color
	Surface                     mygoui.Color
	SurfaceElevated             mygoui.Color
	SurfaceHover                mygoui.Color
	SurfacePressed              mygoui.Color
	ControlHover                mygoui.Color
	ControlPressed              mygoui.Color
	Border                      mygoui.Color
	BorderHover                 mygoui.Color
	Text                        mygoui.Color
	TextMuted                   mygoui.Color
	Accent                      mygoui.Color
	AccentHover                 mygoui.Color
	AccentPressed               mygoui.Color
	AccentText                  mygoui.Color
	Focus                       mygoui.Color
	Selection                   mygoui.Color
	Danger                      mygoui.Color
	Warning                     mygoui.Color
	Success                     mygoui.Color
	BadgeBg                     mygoui.Color
	BadgeText                   mygoui.Color
	TitleBarBg                  mygoui.Color
	TitleBarBorder              mygoui.Color
	TitleBarButtonText          mygoui.Color
	TimelineBg                  mygoui.Color
	TimelineRulerBg             mygoui.Color
	TimelineTickMajor           mygoui.Color
	TimelineTickMinor           mygoui.Color
	TimelineClipA               mygoui.Color
	TimelineClipB               mygoui.Color
	TimelineClipBorder          mygoui.Color
	TimelineClipSelected        mygoui.Color
	TimelineClipScrim           mygoui.Color
	TimelineWaveformFill        mygoui.Color
	TimelineWaveformSelected    mygoui.Color
	TimelinePlayhead            mygoui.Color
	TimelineInsertLine          mygoui.Color
	TimelineTrimHandle          mygoui.Color
	TimelineScrollbarTrack      mygoui.Color
	TimelineScrollbarThumb      mygoui.Color
	TimelineScrollbarThumbHover mygoui.Color
	PreviewStageBg              mygoui.Color
	PreviewOverlayBg            mygoui.Color
	PreviewOverlayText          mygoui.Color
	SliderTrack                 mygoui.Color
	SliderFill                  mygoui.Color
	SliderThumb                 mygoui.Color
	TooltipBg                   mygoui.Color
	TooltipBorder               mygoui.Color
	TooltipText                 mygoui.Color
	TooltipKbdBg                mygoui.Color
	TooltipKbdText              mygoui.Color
}

// TypographyTokens defines centralized font families, sizes, weights, and features.
type TypographyTokens struct {
	SansFamily     string
	MonoFamily     string
	TabularNums    string
	SizeXS         float32
	SizeSM         float32
	SizeBase       float32
	SizeMD         float32
	SizeLG         float32
	SizeXL         float32
	WeightNormal   int
	WeightMedium   int
	WeightSemibold int
}

// SpacingTokens defines centralized layout spacing and chrome dimensions in DIPs.
type SpacingTokens struct {
	XS                    float32
	SM                    float32
	MD                    float32
	LG                    float32
	XL                    float32
	TitleBarHeight        float32
	TooltipOffset         float32
	TooltipPadY           float32
	TooltipPadX           float32
	KbdPadY               float32
	KbdPadX               float32
	ModalMaxWidth         float32
	CardMaxWidth          float32
	SidebarDefaultWidth   float32
	SidebarMinWidth       float32
	SidebarMaxWidth       float32
	InspectorDefaultWidth float32
	InspectorMinWidth     float32
	PreviewMinWidth       float32
	ConfirmListMaxHeight  float32
	TimelineDefaultHeight float32
	TimelineMinHeight     float32
	PreviewMinHeight      float32
	SplitHandleGrip       float32
	ThumbWidth            float32
	ThumbHeight           float32
	StatusDotSize         float32
	EmptyIconSize         float32
	ThumbIconSize         float32
	CardInfoGap           float32
	BadgePadY             float32
	BadgePadX             float32
	CountBadgePadY        float32
	CountBadgePadX        float32
	SpinnerSizeSM         float32
	SpinnerSizeMD         float32
	ProgressBarHeight     float32
	TimelineToolbarHeight float32
	TimelineRulerHeight   float32
	// TimelineTrackPadTop is tighter than TimelineTrackPadBottom because the
	// waveform above the clip lane is non-interactive and visually light.
	TimelineTrackPadTop             float32
	TimelineTrackPadBottom          float32
	TimelineClipMinHeight           float32
	TimelineClipMaxHeight           float32
	TimelineWaveformHeight          float32
	TimelineClipBorderWidth         float32
	TimelineClipSelectedBorderWidth float32
	TimelineScrollbarHeight         float32
	TimelinePlayheadHeadW           float32
	TimelinePlayheadHeadH           float32
	TimelineRulerMinMajorPx         float32
	TimelineTrimHotzoneWidth        float32
	TimelineTrimHandleWidth         float32
	TimelineSplitMarkerSize         float32
	TimelineSplitPillSize           float32
	TimelineSplitHitRadius          float32
	TimelineContextMenuWidth        float32
	PreviewControlBarHeight         float32
	VolumePopoverWidth              float32
	VolumeSliderHeight              float32
	TransportBtnSize                float32
	SliderHeight                    float32
	ProjectBannerHeight             float32
	SpeedBtnMinWidth                float32
	SpeedBtnHeight                  float32
	SpeedPopoverWidth               float32
	SpeedOptionHeight               float32
	UpdateNotesMaxHeight            float32
	SettingsModalChromeReserve      float32
	SettingsModalMinBodyHeight      float32
	RecentPopoverWidth              float32
	RecentPopoverMaxHeight          float32
}

// RadiusTokens defines centralized corner radii in DIPs.
type RadiusTokens struct {
	SM   float32
	MD   float32
	LG   float32
	XL   float32
	Pill float32
}

// MotionTokens defines centralized UI animation durations (120–180ms).
type MotionTokens struct {
	Fast                   time.Duration
	Standard               time.Duration
	Smooth                 time.Duration
	Hover                  time.Duration
	Press                  time.Duration
	TooltipDelay           time.Duration
	ProgressSpringDuration time.Duration
}

// Typography is the single source of truth for text styling across the app.
var Typography = TypographyTokens{
	SansFamily:     "",
	MonoFamily:     "Cascadia Mono",
	TabularNums:    "tnum",
	SizeXS:         11,
	SizeSM:         12,
	SizeBase:       13,
	SizeMD:         14,
	SizeLG:         16,
	SizeXL:         18,
	WeightNormal:   400,
	WeightMedium:   500,
	WeightSemibold: 600,
}

// Spacing is the single source of truth for spacing and chrome dimensions.
var Spacing = SpacingTokens{
	XS:                              4,
	SM:                              8,
	MD:                              12,
	LG:                              16,
	XL:                              24,
	TitleBarHeight:                  36,
	TooltipOffset:                   6,
	TooltipPadY:                     4,
	TooltipPadX:                     8,
	KbdPadY:                         1,
	KbdPadX:                         5,
	ModalMaxWidth:                   540,
	CardMaxWidth:                    480,
	SidebarDefaultWidth:             300,
	SidebarMinWidth:                 300,
	SidebarMaxWidth:                 520,
	InspectorDefaultWidth:           256,
	InspectorMinWidth:               224,
	PreviewMinWidth:                 320,
	ConfirmListMaxHeight:            200,
	TimelineDefaultHeight:           194,
	TimelineMinHeight:               194,
	PreviewMinHeight:                200,
	SplitHandleGrip:                 6,
	ThumbWidth:                      80,
	ThumbHeight:                     48,
	StatusDotSize:                   6,
	EmptyIconSize:                   22,
	ThumbIconSize:                   14,
	CardInfoGap:                     2,
	BadgePadY:                       1,
	BadgePadX:                       5,
	CountBadgePadY:                  2,
	CountBadgePadX:                  6,
	SpinnerSizeSM:                   12,
	SpinnerSizeMD:                   16,
	ProgressBarHeight:               4,
	TimelineToolbarHeight:           32,
	TimelineRulerHeight:             26,
	TimelineTrackPadTop:             4,
	TimelineTrackPadBottom:          10,
	TimelineClipMinHeight:           56,
	TimelineClipMaxHeight:           96,
	TimelineWaveformHeight:          20,
	TimelineClipBorderWidth:         0.75,
	TimelineClipSelectedBorderWidth: 1,
	TimelineScrollbarHeight:         10,
	TimelinePlayheadHeadW:           10,
	TimelinePlayheadHeadH:           8,
	TimelineRulerMinMajorPx:         88,
	TimelineTrimHotzoneWidth:        8,
	TimelineTrimHandleWidth:         2,
	TimelineSplitMarkerSize:         7,
	TimelineSplitPillSize:           16,
	TimelineSplitHitRadius:          8,
	TimelineContextMenuWidth:        188,
	PreviewControlBarHeight:         40,
	VolumePopoverWidth:              40,
	VolumeSliderHeight:              96,
	TransportBtnSize:                24,
	SliderHeight:                    20,
	ProjectBannerHeight:             28,
	SpeedBtnMinWidth:                38,
	SpeedBtnHeight:                  20,
	SpeedPopoverWidth:               60,
	SpeedOptionHeight:               22,
	UpdateNotesMaxHeight:            96,
	SettingsModalChromeReserve:      96,
	SettingsModalMinBodyHeight:      240,
	RecentPopoverWidth:              280,
	RecentPopoverMaxHeight:          260,
}

// Radius is the single source of truth for corner radii.
var Radius = RadiusTokens{
	SM:   4,
	MD:   6,
	LG:   8,
	XL:   12,
	Pill: 999,
}

// Motion is the single source of truth for transition durations.
var Motion = MotionTokens{
	Fast:                   120 * time.Millisecond,
	Standard:               150 * time.Millisecond,
	Smooth:                 180 * time.Millisecond,
	Hover:                  120 * time.Millisecond,
	Press:                  60 * time.Millisecond,
	TooltipDelay:           420 * time.Millisecond,
	ProgressSpringDuration: 320 * time.Millisecond,
}

var darkPalette = Palette{
	Dark:                        true,
	Background:                  mygoui.Hex("#09090b"),
	Surface:                     mygoui.Hex("#111113"),
	SurfaceElevated:             mygoui.Hex("#18181b"),
	SurfaceHover:                mygoui.Hex("#202024"),
	SurfacePressed:              mygoui.Hex("#2e2e34"),
	ControlHover:                mygoui.Hex("#323238"),
	ControlPressed:              mygoui.Hex("#3f3f46"),
	Border:                      mygoui.Hex("#27272a"),
	BorderHover:                 mygoui.Hex("#52525b"),
	Text:                        mygoui.Hex("#fafafa"),
	TextMuted:                   mygoui.Hex("#a1a1aa"),
	Accent:                      mygoui.Hex("#fafafa"),
	AccentHover:                 mygoui.Hex("#e4e4e7"),
	AccentPressed:               mygoui.Hex("#d4d4d8"),
	AccentText:                  mygoui.Hex("#09090b"),
	Focus:                       mygoui.Hex("#d4d4d8"),
	Selection:                   mygoui.Hex("#27272a"),
	Danger:                      mygoui.Hex("#ef4444"),
	Warning:                     mygoui.Hex("#f59e0b"),
	Success:                     mygoui.Hex("#22c55e"),
	BadgeBg:                     mygoui.Hex("#2a2a30"),
	BadgeText:                   mygoui.Hex("#e4e4e7"),
	TitleBarBg:                  mygoui.Hex("#09090b"),
	TitleBarBorder:              mygoui.Hex("#27272a"),
	TitleBarButtonText:          mygoui.Hex("#d4d4d8"),
	TimelineBg:                  mygoui.Hex("#0c0c0e"),
	TimelineRulerBg:             mygoui.Hex("#111113"),
	TimelineTickMajor:           mygoui.Hex("#52525b"),
	TimelineTickMinor:           mygoui.Hex("#2e2e34"),
	TimelineClipA:               mygoui.Hex("#1e1e23"),
	TimelineClipB:               mygoui.Hex("#26262c"),
	TimelineClipBorder:          mygoui.Hex("#3a3a42"),
	TimelineClipSelected:        mygoui.Hex("#fafafa"),
	TimelineClipScrim:           mygoui.RGBA(9, 9, 11, 0.72),
	TimelineWaveformFill:        mygoui.RGBA(250, 250, 250, 0.24),
	TimelineWaveformSelected:    mygoui.RGBA(250, 250, 250, 0.38),
	TimelinePlayhead:            mygoui.Hex("#fafafa"),
	TimelineInsertLine:          mygoui.Hex("#fafafa"),
	TimelineTrimHandle:          mygoui.Hex("#fafafa"),
	TimelineScrollbarTrack:      mygoui.Hex("#141418"),
	TimelineScrollbarThumb:      mygoui.Hex("#3f3f46"),
	TimelineScrollbarThumbHover: mygoui.Hex("#52525b"),
	PreviewStageBg:              mygoui.Hex("#070709"),
	PreviewOverlayBg:            mygoui.RGBA(9, 9, 11, 0.78),
	PreviewOverlayText:          mygoui.Hex("#fafafa"),
	SliderTrack:                 mygoui.Hex("#27272a"),
	SliderFill:                  mygoui.Hex("#fafafa"),
	SliderThumb:                 mygoui.Hex("#fafafa"),
	TooltipBg:                   mygoui.Hex("#1c1c20"),
	TooltipBorder:               mygoui.Hex("#3a3a42"),
	TooltipText:                 mygoui.Hex("#fafafa"),
	TooltipKbdBg:                mygoui.Hex("#2a2a30"),
	TooltipKbdText:              mygoui.Hex("#d4d4d8"),
}

var lightPalette = Palette{
	Dark:                        false,
	Background:                  mygoui.Hex("#ffffff"),
	Surface:                     mygoui.Hex("#ffffff"),
	SurfaceElevated:             mygoui.Hex("#f4f4f5"),
	SurfaceHover:                mygoui.Hex("#ececef"),
	SurfacePressed:              mygoui.Hex("#e0e0e5"),
	ControlHover:                mygoui.Hex("#dcdce0"),
	ControlPressed:              mygoui.Hex("#d0d0d6"),
	Border:                      mygoui.Hex("#e4e4e7"),
	BorderHover:                 mygoui.Hex("#a1a1aa"),
	Text:                        mygoui.Hex("#09090b"),
	TextMuted:                   mygoui.Hex("#71717a"),
	Accent:                      mygoui.Hex("#18181b"),
	AccentHover:                 mygoui.Hex("#27272a"),
	AccentPressed:               mygoui.Hex("#3f3f46"),
	AccentText:                  mygoui.Hex("#fafafa"),
	Focus:                       mygoui.Hex("#18181b"),
	Selection:                   mygoui.Hex("#e4e4e7"),
	Danger:                      mygoui.Hex("#dc2626"),
	Warning:                     mygoui.Hex("#d97706"),
	Success:                     mygoui.Hex("#16a34a"),
	BadgeBg:                     mygoui.Hex("#e4e4e7"),
	BadgeText:                   mygoui.Hex("#27272a"),
	TitleBarBg:                  mygoui.Hex("#fafafa"),
	TitleBarBorder:              mygoui.Hex("#e4e4e7"),
	TitleBarButtonText:          mygoui.Hex("#3f3f46"),
	TimelineBg:                  mygoui.Hex("#f8f8fa"),
	TimelineRulerBg:             mygoui.Hex("#f4f4f5"),
	TimelineTickMajor:           mygoui.Hex("#a1a1aa"),
	TimelineTickMinor:           mygoui.Hex("#d4d4d8"),
	TimelineClipA:               mygoui.Hex("#eaecef"),
	TimelineClipB:               mygoui.Hex("#e0e2e7"),
	TimelineClipBorder:          mygoui.Hex("#c8cbd2"),
	TimelineClipSelected:        mygoui.Hex("#18181b"),
	TimelineClipScrim:           mygoui.RGBA(255, 255, 255, 0.80),
	TimelineWaveformFill:        mygoui.RGBA(24, 24, 27, 0.20),
	TimelineWaveformSelected:    mygoui.RGBA(24, 24, 27, 0.34),
	TimelinePlayhead:            mygoui.Hex("#09090b"),
	TimelineInsertLine:          mygoui.Hex("#09090b"),
	TimelineTrimHandle:          mygoui.Hex("#18181b"),
	TimelineScrollbarTrack:      mygoui.Hex("#ececef"),
	TimelineScrollbarThumb:      mygoui.Hex("#b8b8c0"),
	TimelineScrollbarThumbHover: mygoui.Hex("#8a8a94"),
	PreviewStageBg:              mygoui.Hex("#f4f4f5"),
	PreviewOverlayBg:            mygoui.RGBA(255, 255, 255, 0.88),
	PreviewOverlayText:          mygoui.Hex("#09090b"),
	SliderTrack:                 mygoui.Hex("#e4e4e7"),
	SliderFill:                  mygoui.Hex("#18181b"),
	SliderThumb:                 mygoui.Hex("#18181b"),
	TooltipBg:                   mygoui.Hex("#18181b"),
	TooltipBorder:               mygoui.Hex("#27272a"),
	TooltipText:                 mygoui.Hex("#fafafa"),
	TooltipKbdBg:                mygoui.Hex("#2e2e34"),
	TooltipKbdText:              mygoui.Hex("#e4e4e7"),
}

// ParseMode converts a raw string into a valid Mode, falling back to ModeDark.
func ParseMode(s string) Mode {
	switch Mode(strings.ToLower(strings.TrimSpace(s))) {
	case ModeSystem:
		return ModeSystem
	case ModeDark:
		return ModeDark
	case ModeLight:
		return ModeLight
	default:
		return ModeDark
	}
}

// NormalizeMode ensures m is one of the supported Mode constants.
func NormalizeMode(m Mode) Mode {
	return ParseMode(string(m))
}

// Resolve returns the concrete Palette for the requested theme mode and system dark flag.
func Resolve(mode Mode, systemDark bool) Palette {
	switch NormalizeMode(mode) {
	case ModeLight:
		return lightPalette
	case ModeDark:
		return darkPalette
	case ModeSystem:
		if systemDark {
			return darkPalette
		}
		return lightPalette
	default:
		return darkPalette
	}
}

// ToggleDarkLight switches between explicit Dark and Light modes based on the current resolved state.
func ToggleDarkLight(mode Mode, systemDark bool) Mode {
	if Resolve(mode, systemDark).Dark {
		return ModeLight
	}
	return ModeDark
}

// ToMyGoTheme converts a Palette into a configured *mygoui.Theme.
func ToMyGoTheme(p Palette) *mygoui.Theme {
	var base *mygoui.Theme
	if p.Dark {
		base = mygoui.DarkTheme()
	} else {
		base = mygoui.LightTheme()
	}
	t := *base
	t.Dark = p.Dark
	t.Background = p.Background
	t.Surface = p.Surface
	t.SurfaceHover = p.SurfaceHover
	t.SurfacePressed = p.SurfacePressed
	t.Border = p.Border
	t.Text = p.Text
	t.TextMuted = p.TextMuted
	t.Accent = p.Accent
	t.AccentHover = p.AccentHover
	t.AccentPressed = p.AccentPressed
	t.AccentText = p.AccentText
	t.InactiveAccent = p.SurfacePressed
	t.Focus = p.Focus
	t.Selection = p.Selection
	t.Danger = p.Danger
	t.Warning = p.Warning
	t.Success = p.Success
	t.Inverse = p.TooltipBg
	t.InverseText = p.TooltipText
	t.Radius = Radius.MD
	t.Spacing = Spacing.XS
	t.FontSize = Typography.SizeBase
	t.Font = Typography.SansFamily
	t.TooltipDelay = Motion.TooltipDelay
	return &t
}
