package models

// ShiftDefinition defines a factory shift window and expected durations.
type ShiftDefinition struct {
	Name        string  `json:"name"`
	StartTime   string  `json:"start_time"` // "HH:MM"
	EndTime     string  `json:"end_time"`   // "HH:MM"
	ClockHours  float64 `json:"clock_hours"`
	NetHours    float64 `json:"net_hours"`
	IsOvernight bool    `json:"is_overnight"`
}

// GeoFenceConfig defines the allowed GPS boundary around the factory gate.
type GeoFenceConfig struct {
	Enabled      bool    `json:"enabled"`
	Latitude     float64 `json:"latitude"`
	Longitude    float64 `json:"longitude"`
	RadiusMeters int     `json:"radius_meters"`
}

// NotificationConfig stores per-company owner punch alert preferences and free delivery channels.
type NotificationConfig struct {
	Enabled            bool   `json:"enabled"`
	NotifyOnIn         bool   `json:"notify_on_in"`
	NotifyOnOut        bool   `json:"notify_on_out"`
	SoundEnabled       bool   `json:"sound_enabled"`
	VoiceEnabled       bool   `json:"voice_enabled"`
	BrowserPushEnabled bool   `json:"browser_push_enabled"`
	TelegramEnabled    bool   `json:"telegram_enabled"`
	TelegramBotToken   string `json:"telegram_bot_token,omitempty"`
	TelegramChatID     string `json:"telegram_chat_id,omitempty"`
	HasTelegramToken   bool   `json:"has_telegram_token,omitempty"`
	TelegramTokenMask  string `json:"telegram_token_mask,omitempty"`
	WebhookEnabled     bool   `json:"webhook_enabled"`
	WebhookURL         string `json:"webhook_url,omitempty"`
}

// OwnerNotification represents an inbox notification generated when a worker punches in or out.
type OwnerNotification struct {
	ID             string  `json:"id"`
	CompanyID      string  `json:"company_id"`
	PunchID        string  `json:"punch_id,omitempty"`
	WorkerID       string  `json:"worker_id"`
	WorkerName     string  `json:"worker_name"`
	WorkerHindi    string  `json:"worker_hindi"`
	PunchType      string  `json:"punch_type"` // "IN", "OUT", or "TEST"
	DateStr        string  `json:"date_str"`
	TimeStr        string  `json:"time_str"`
	DistanceMeters float64 `json:"distance_meters"`
	Title          string  `json:"title"`
	Message        string  `json:"message"`
	IsRead         bool    `json:"is_read"`
	CreatedAt      string  `json:"created_at"`
}

// PushSubscription represents a browser Web Push subscription tied to a company workspace.
type PushSubscription struct {
	ID        string `json:"id,omitempty"`
	CompanyID string `json:"company_id"`
	Endpoint  string `json:"endpoint"`
	P256DH    string `json:"p256dh"`
	Auth      string `json:"auth"`
	UserAgent string `json:"user_agent,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// VAPIDKeys holds the ECDSA P-256 keypair used to authenticate Web Push notifications.
type VAPIDKeys struct {
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
	Subject    string `json:"subject"`
}

// WorkerProfile represents an employee enrolled in a company workspace.
type WorkerProfile struct {
	WorkerID       string  `json:"worker_id"`
	Name           string  `json:"name"`
	HindiName      string  `json:"hindi_name"`
	Role           string  `json:"role"`
	DailyWage      float64 `json:"daily_wage"`
	MonthlySalary  float64 `json:"monthly_salary"`
	PayType        string  `json:"pay_type"` // "monthly_ot", "monthly_no_ot", "hourly"
	HasPIN         bool    `json:"has_pin,omitempty"`
	HasFace        bool    `json:"has_face,omitempty"`
	FaceEnrolledAt string  `json:"face_enrolled_at,omitempty"`
	FaceThumb      string  `json:"-"`
}

// WorkerFaceRecord holds server-side biometric enrollment data for matching a worker.
type WorkerFaceRecord struct {
	WorkerID      string    `json:"worker_id"`
	Name          string    `json:"name"`
	HindiName     string    `json:"hindi_name"`
	HasPIN        bool      `json:"has_pin"`
	FaceEmbedding []float64 `json:"face_embedding"`
	FaceThumb     string    `json:"face_thumb,omitempty"`
}

// RulesConfig stores attendance, break, grace, and overtime policy settings.
type RulesConfig struct {
	FoodBreakMinutes             int      `json:"food_break_minutes"`
	GracePeriodMinutes           int      `json:"grace_period_minutes"`
	StandardNetHours             float64  `json:"standard_net_hours"`
	NegativeOTEnabled            bool     `json:"negative_ot_enabled"`
	LateEntryShiftsEnd           bool     `json:"late_entry_shifts_end"`
	EarlyEntryCountsOT           bool     `json:"early_entry_counts_ot"`
	SundayIsFullOT               bool     `json:"sunday_is_full_ot"`
	MarkedHolidays               []string `json:"marked_holidays"`
	DoubleShiftMergeThresholdMin int      `json:"double_shift_merge_threshold_mins"`
}

// SalaryConfig stores payroll rate and deduction configuration.
type SalaryConfig struct {
	WageType            string  `json:"wage_type"` // "daily", "monthly", "hourly"
	BaseRate            float64 `json:"base_rate"`
	StandardMonthlyDays int     `json:"standard_monthly_days"`
	StandardHoursPerDay float64 `json:"standard_hours_per_day"`
	OTMultiplier        float64 `json:"ot_multiplier"`
	Deductions          float64 `json:"deductions"`
	CurrencySymbol      string  `json:"currency_symbol,omitempty"`
}

// LivePunch represents a single IN or OUT attendance tap recorded in the database.
type LivePunch struct {
	ID             string  `json:"id"`
	DateStr        string  `json:"date_str"`
	WorkerID       string  `json:"worker_id"`
	WorkerName     string  `json:"worker_name"`
	WorkerHindi    string  `json:"worker_hindi"`
	PunchType      string  `json:"punch_type"` // "IN" or "OUT"
	TimeStr        string  `json:"time_str"`   // "HH:MM"
	DistanceMeters float64 `json:"distance_meters"`
	Source         string  `json:"source,omitempty"`
	RecordedAt     string  `json:"recorded_at"`
}

// Workspace represents an isolated multi-tenant company workspace.
type Workspace struct {
	CompanyID               string             `json:"company_id"`
	OwnerID                 string             `json:"owner_id,omitempty"`
	OwnerEmail              string             `json:"owner_email,omitempty"`
	CompanyName             string             `json:"company_name"`
	CompanySubtext          string             `json:"company_subtext"`
	LogoFilename            string             `json:"logo_filename,omitempty"`
	LogoURL                 string             `json:"logo_url,omitempty"`
	Shifts                  []ShiftDefinition  `json:"shifts"`
	Rules                   RulesConfig        `json:"rules"`
	SalaryConfig            SalaryConfig       `json:"salary_config"`
	Geofence                GeoFenceConfig     `json:"geofence"`
	Notifications           NotificationConfig `json:"notifications"`
	Workers                 []WorkerProfile    `json:"workers"`
	LivePunches             []LivePunch        `json:"live_punches"`
	UnreadNotificationCount int                `json:"unread_notification_count"`
}

// WorkspaceSummary is returned in the workspace dropdown list.
type WorkspaceSummary struct {
	CompanyID   string `json:"company_id"`
	CompanyName string `json:"company_name"`
	WorkerCount int    `json:"worker_count"`
	ShiftCount  int    `json:"shift_count"`
}

// CompanyRules bundles workspace rules and shifts for the attendance calculator.
type CompanyRules struct {
	CompanyID    string
	CompanyName  string
	CompanySub   string
	LogoPath     string
	Geofence     GeoFenceConfig
	Shifts       []ShiftDefinition
	Rules        RulesConfig
}

// PunchEntry represents a paired daily entry/exit attendance punch.
type PunchEntry struct {
	DateStr       string `json:"date_str"`
	EntryTimeStr  string `json:"entry_time_str"`
	ExitTimeStr   string `json:"exit_time_str"`
	IsNextDayExit bool   `json:"is_next_day_exit"`
}

// DayRowResult represents one calendar or second-shift row on the attendance sheet.
type DayRowResult struct {
	SNo                 *int   `json:"s_no"`
	DateISO             string `json:"date_iso"`
	DateLabel           string `json:"date_label"`
	EntryTimeDisplay    string `json:"entry_time"`
	ExitTimeDisplay     string `json:"exit_time"`
	ShiftAssigned       string `json:"shift"`
	OTMinutes           *int   `json:"-"`
	OTDisplay           string `json:"ot"`
	RowType             string `json:"row_type"` // "regular", "sunday", "holiday", "missing", "absent", "second_shift"
	IsNegativeOT        bool   `json:"is_negative_ot"`
	CountsAsRegularDay  bool   `json:"-"`
	CountsAsPresentDay  bool   `json:"-"`
}

// MonthlyAttendanceSheet holds the computed monthly rows and totals for one employee.
type MonthlyAttendanceSheet struct {
	EmployeeName       string         `json:"employee_name"`
	MonthYearLabel     string         `json:"month_year"`
	TotalPresentDays   int            `json:"total_present_days"`
	RegularWorkingDays int            `json:"regular_working_days"`
	TotalOTMinutes     int            `json:"total_ot_minutes"`
	TotalOTDisplay     string         `json:"total_ot_display"`
	Rows               []DayRowResult `json:"rows"`
}

// SalaryResult holds the computed payroll figures for an employee's monthly sheet.
type SalaryResult struct {
	EmployeeName   string  `json:"-"`
	MonthYearLabel string  `json:"-"`
	WageType       string  `json:"wage_type"`
	BaseRate       float64 `json:"base_rate"`
	DaysPayable    float64 `json:"days_payable"`
	BasePay        float64 `json:"base_pay"`
	TotalOTHours   float64 `json:"total_ot_hours"`
	OTHourlyRate   float64 `json:"ot_hourly_rate"`
	OTPay          float64 `json:"ot_pay"`
	GrossSalary    float64 `json:"gross_salary"`
	Deductions     float64 `json:"deductions"`
	NetPayable     float64 `json:"net_payable"`
	Currency       string  `json:"currency"`
}

// DefaultShifts returns the 6 standard factory day and night shifts.
func DefaultShifts() []ShiftDefinition {
	return []ShiftDefinition{
		{Name: "6a-2p", StartTime: "06:00", EndTime: "14:00", ClockHours: 8.0, NetHours: 7.5, IsOvernight: false},
		{Name: "8:30a-5p", StartTime: "08:30", EndTime: "17:00", ClockHours: 8.5, NetHours: 8.0, IsOvernight: false},
		{Name: "9a-6p", StartTime: "09:00", EndTime: "18:00", ClockHours: 9.0, NetHours: 8.5, IsOvernight: false},
		{Name: "7p-3:30a", StartTime: "19:00", EndTime: "03:30", ClockHours: 8.5, NetHours: 8.0, IsOvernight: true},
		{Name: "7:30p-4:30a", StartTime: "19:30", EndTime: "04:30", ClockHours: 9.0, NetHours: 8.5, IsOvernight: true},
		{Name: "8p-5:30a", StartTime: "20:00", EndTime: "05:30", ClockHours: 9.5, NetHours: 9.0, IsOvernight: true},
	}
}

// DefaultRulesConfig returns the default factory attendance and overtime policy.
func DefaultRulesConfig() RulesConfig {
	return RulesConfig{
		FoodBreakMinutes:             30,
		GracePeriodMinutes:           10,
		StandardNetHours:             8.0,
		NegativeOTEnabled:            true,
		LateEntryShiftsEnd:           true,
		EarlyEntryCountsOT:           false,
		SundayIsFullOT:               true,
		MarkedHolidays:               []string{"2026-10-02", "2026-10-20"},
		DoubleShiftMergeThresholdMin: 30,
	}
}

// DefaultSalaryConfig returns the default daily-wage payroll settings.
func DefaultSalaryConfig() SalaryConfig {
	return SalaryConfig{
		WageType:            "daily",
		BaseRate:            700.0,
		StandardMonthlyDays: 26,
		StandardHoursPerDay: 8.0,
		OTMultiplier:        1.0,
		Deductions:          500.0,
		CurrencySymbol:      "₹",
	}
}

// DefaultGeoFence returns the default factory geofence coordinates.
func DefaultGeoFence() GeoFenceConfig {
	return GeoFenceConfig{
		Enabled:      true,
		Latitude:     28.5355,
		Longitude:    77.2732,
		RadiusMeters: 150,
	}
}

// DefaultNotificationConfig returns the default owner notification settings for a workspace.
func DefaultNotificationConfig() NotificationConfig {
	return NotificationConfig{
		Enabled:            true,
		NotifyOnIn:         true,
		NotifyOnOut:        true,
		SoundEnabled:       true,
		VoiceEnabled:       false,
		BrowserPushEnabled: true,
		TelegramEnabled:    false,
		WebhookEnabled:     false,
	}
}

// DefaultCompanyRules returns default calculation rules for tests and fallback use.
func DefaultCompanyRules() CompanyRules {
	return CompanyRules{
		CompanyID:   "APEX-882",
		CompanyName: "Apex Precision Engineering Works Ltd.",
		CompanySub:  "Plot No. 42, Okhla Industrial Area Phase-III, New Delhi - 110020",
		Geofence:    DefaultGeoFence(),
		Shifts:      DefaultShifts(),
		Rules:       DefaultRulesConfig(),
	}
}
