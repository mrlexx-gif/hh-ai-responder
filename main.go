package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	acceptHeader            = "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7"
	acceptLanguageHeader    = "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7"
	aiRetryDelay            = 3 * time.Second
	botRecruiterAnswer      = "Спасибо!\nВаши ответы отправлены работодателю. Если ваш отклик его заинтересует, он напишет в этом же чате или позвонит по номеру, который вы указали."
	chatCompletionsPath     = "/v1/chat/completions"
	defaultAIAttempts       = 2
	defaultAIBaseURL        = "http://localhost:11434"
	defaultAIConnectTimeout = 5 * time.Second
	defaultAIModel          = "llama3:8b"
	defaultAITimeout        = 30 * time.Second
	defaultChatAgeLimit     = 72 * time.Hour
	defaultChatInterval     = 1 * time.Minute
	defaultHost             = "hh.ru"
	defaultMaxChatPages     = 10
	defaultGithubURL        = "https://github.com/s3rgeym"
	defaultRequestInterval  = 1200 * time.Millisecond
	defaultWorkers          = 2
	secCHUAHeader           = `"Chromium";v="151", "Google Chrome";v="151", "Not-A.Brand";v="99"`
	userAgent               = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36"
)

type LogLevel int

const (
	LevelDebug LogLevel = iota
	LevelInfo
	LevelWarn
	LevelError
)

var (
	logger                  *Logger
	latesteResumeHashRegexp = regexp.MustCompile(`"latestResumeHash":"([a-f0-9]{30,})"`)
	userIdRegexp            = regexp.MustCompile(`"userId":(\d+)`)
)

type Config struct {
	SearchURL               string
	CookiesPath             string
	LogLevel                string
	Resume                  string
	MaxResponses            int
	AIBaseURL               string
	AIModel                 string
	AIAPIKey                string
	AITimeout               time.Duration
	AIConnectTimeout        time.Duration
	AIAttempts              int
	ExtraLetterPrompt       string
	ExtraTestSolutionPrompt string
	RequestInterval         time.Duration
	ChatInterval            time.Duration
	MaxChatPages            int
	ChatAgeLimit            time.Duration
	OutputPath              string
	Contacts                string
	GithubURL               string
	ListResumes             bool
	ForceLetter             bool
	ExtraChatReplyPrompt    string
	PromptsDir              string
}

type Vacancy struct {
	ID                     int               `json:"vacancyId"`
	Name                   string            `json:"name"`
	WorkSchedule           string            `json:"@workSchedule"`
	Links                  map[string]string `json:"links"`
	TotalResponsesCount    int               `json:"totalResponsesCount"`
	Area                   NamedObject       `json:"area"`
	Company                Company           `json:"company"`
	Compensation           Compensation      `json:"compensation"`
	CreationTime           string            `json:"creationTime"`
	LastChangeTime         ChangeTime        `json:"lastChangeTime"`
	UserLabels             []string          `json:"userLabels"`
	ResponseLetterRequired bool              `json:"@responseLetterRequired"`
	UserTestPresent        bool              `json:"userTestPresent"`
	Archived               bool              `json:"archived"`
	ResponseURL            string            `json:"response_url"`
}

type NamedObject struct {
	Name string `json:"name"`
}

type Company struct {
	ID             int    `json:"id"`
	Name           string `json:"name"`
	CompanySiteURL string `json:"companySiteUrl"`
}

// type Compensation struct {
// 	From         int    `json:"from"`
// 	To           int    `json:"to"`
// 	CurrencyCode string `json:"currencyCode"`
// }

type ChangeTime struct {
	Value string `json:"$"`
}

type VacancyTest struct {
	UIDPk       string `json:"uidPk"`
	GUID        string `json:"guid"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    string `json:"required"`
	StartTime   string `json:"startTime"`
	Tasks       []Task `json:"tasks"`
}

type Task struct {
	ID                 int        `json:"id"`
	Description        string     `json:"description"`
	Multiple           string     `json:"multiple"`
	Open               string     `json:"open"`
	CandidateSolutions []Solution `json:"candidateSolutions"`
}

type Solution struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Title string `json:"title"`
	Value string `json:"value"`
}

type TestSolutionsResponse struct {
	Solutions []TestSolution `json:"solutions"`
}

type TestSolution struct {
	TaskID       int    `json:"task_id"`
	SolutionID   *int   `json:"solution_id,omitempty"`
	TextSolution string `json:"text_solution,omitempty"`
}

type SolutionFields struct {
	SolutionID   int
	TextSolution string
	HasChoice    bool
}

type ApplyResult struct {
	Type           string    `json:"type"`
	Resume         string    `json:"resume"`
	ResumeTitle    string    `json:"resume_title"`
	VacancyID      int       `json:"vacancy_id"`
	URL            string    `json:"url"`
	Name           string    `json:"name"`
	Letter         string    `json:"letter"`
	AppliedAt      time.Time `json:"applied_at"`
	ResponsesCount int       `json:"responses_count"`
	TestSolutions  []QAPair  `json:"test_solutions,omitempty"`
}

type ChatResult struct {
	Type        string    `json:"type"`
	Resume      string    `json:"resume"`
	ResumeTitle string    `json:"resume_title"`
	ChatId      int64     `json:"chat_id"`
	EmployerMsg string    `json:"employer_message"`
	Reply       string    `json:"reply"`
	SentAt      time.Time `json:"sent_at"`
}

type ResumeTouchResult struct {
	Type        string    `json:"type"`
	Resume      string    `json:"resume"`
	ResumeTitle string    `json:"resume_title"`
	Updated     bool      `json:"updated"`
	Time        time.Time `json:"time"`
}

type ErrorResult struct {
	Type    string         `json:"type"`
	Context map[string]any `json:"context"`
	Error   string         `json:"error"`
	Time    time.Time      `json:"time"`
}

type QAPair struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// ===== Chat API Types =====
type ChatsResponse struct {
	Chats            ChatsList                  `json:"chats"`
	ChatsDisplayInfo map[string]ChatDisplayInfo `json:"chatsDisplayInfo"`
	Resources        ChatsResources             `json:"resources"`
}

type ChatsList struct {
	Page    int `json:"page"`
	PerPage int `json:"per_page"`
	Pages   int `json:"pages"`
	Found   int `json:"found"`
	// NextFrom — непрозрачный курсор hh.ru. hh.ru не отдаёт page/per_page/pages,
	// поэтому пагинация возможна только по этому курсору (параметр from).
	NextFrom string         `json:"nextFrom"`
	Items    []ChatListItem `json:"items"`
}

type ChatListItem struct {
	Id                               int64             `json:"id"`
	Type                             string            `json:"type"`
	SubType                          interface{}       `json:"subType"`
	UnreadCount                      int               `json:"unreadCount"`
	Resources                        ChatItemResources `json:"resources"`
	Pinned                           bool              `json:"pinned"`
	NotificationEnabled              bool              `json:"notificationEnabled"`
	OwnerViolatesRules               bool              `json:"ownerViolatesRules"`
	CurrentParticipantID             string            `json:"currentParticipantId"`
	LastMessage                      *ChatMessage      `json:"lastMessage,omitempty"`
	LastViewedByOpponentMessageID    int64             `json:"lastViewedByOpponentMessageId"`
	LastViewedByCurrentUserMessageID *int64            `json:"lastViewedByCurrentUserMessageId"`
	ParticipantsIDs                  []string          `json:"participantsIds"`
	OnlineUntilTime                  *time.Time        `json:"onlineUntilTime"`
	LastActivityTime                 time.Time         `json:"lastActivityTime"`
}

type ChatDataResponse struct {
	Chat             ChatDetail        `json:"chat"`
	Resources        ExtendedResources `json:"resources"`
	MissingResources MissingResources  `json:"missingResources"`
	Display          ChatDisplay       `json:"display"`
	ChatStates       ChatStates        `json:"chatStates"`
	Suggestions      Suggestions       `json:"suggestions"`
	HasButtons       bool              `json:"hasMessagesWithTextButtons"`
	CallAvailable    bool              `json:"callAvailable"`
	TopicStates      interface{}       `json:"negotiationTopicsAvailableStates"`
}

type ChatDetail struct {
	ID                               int64             `json:"id"`
	Type                             string            `json:"type"`
	SubType                          interface{}       `json:"subType"`
	BlockInfo                        interface{}       `json:"blockInfo"`
	UnreadCount                      int               `json:"unreadCount"`
	Resources                        ChatItemResources `json:"resources"`
	Pinned                           bool              `json:"pinned"`
	NotificationEnabled              bool              `json:"notificationEnabled"`
	WritePossibility                 WritePossibility  `json:"writePossibility"`
	Operations                       Operations        `json:"operations"`
	OwnerViolatesRules               bool              `json:"ownerViolatesRules"`
	Messages                         ChatMessages      `json:"messages"`
	CurrentParticipantID             string            `json:"currentParticipantId"`
	LastViewedByOpponentMessageID    int64             `json:"lastViewedByOpponentMessageId"`
	LastViewedByCurrentUserMessageID *int64            `json:"lastViewedByCurrentUserMessageId"`
	ParticipantsIDs                  []string          `json:"participantsIds"`
	OnlineUntilTime                  *time.Time        `json:"onlineUntilTime"`
	LastActivityTime                 time.Time         `json:"lastActivityTime"`
}

type WritePossibility struct {
	Name                 string   `json:"name"`
	WriteDisabledReasons []string `json:"writeDisabledReasons"`
}

type Operations struct {
	Enabled []string `json:"enabled"`
}

type ChatItemResources struct {
	Vacancy          []string `json:"VACANCY"`
	NegotiationTopic []string `json:"NEGOTIATION_TOPIC"`
	Resume           []string `json:"RESUME"`
	Unknown          []string `json:"UNKNOWN"`
}

type ChatMessages struct {
	Items   []ChatMessage `json:"items"`
	HasMore bool          `json:"hasMore"`
}

type ChatMessage struct {
	ID                   int64               `json:"id"`
	ChatID               int64               `json:"chatId"`
	CreationTime         time.Time           `json:"creationTime"`
	Text                 string              `json:"text"`
	Resources            ChatItemResources   `json:"resources,omitempty"`
	Type                 string              `json:"type"`
	CanEdit              bool                `json:"canEdit"`
	CanDelete            bool                `json:"canDelete"`
	WorkflowTransitionID int64               `json:"workflowTransitionId"`
	OnlyVisibleForMyType bool                `json:"onlyVisibleForMyType"`
	Flags                MessageFlags        `json:"flags"`
	HasContent           bool                `json:"hasContent"`
	Hidden               bool                `json:"hidden"`
	WorkflowTransition   *WorkflowTransition `json:"workflowTransition"`
	ParticipantDisplay   ParticipantDisplay  `json:"participantDisplay"`
	ParticipantID        string              `json:"participantId"`
	Actions              *MessageActions     `json:"actions,omitempty"`
}

type MessageActions struct {
	TextButtons []TextButton `json:"text_buttons"`
}

type TextButton struct {
	Size string `json:"size"`
	Text string `json:"text"`
}

type MessageFlags struct {
	ShouldCheckLinks bool `json:"shouldCheckLinks"`
}

type WorkflowTransition struct {
	ID                  int64  `json:"id"`
	TopicID             int64  `json:"topicId"`
	ApplicantState      string `json:"applicantState"`
	DeclinedByApplicant bool   `json:"declinedByApplicant"`
}

type ParticipantDisplay struct {
	Name   string `json:"name"`
	IsBot  bool   `json:"isBot"`
	Avatar string `json:"avatar,omitempty"`
}

type ExtendedResources struct {
	Vacancies         map[string]ChatDetailVacancy `json:"vacancies"`
	Employers         map[string]interface{}       `json:"employers"`
	Resumes           map[string]Resume            `json:"resumes"`
	ResumeHashById    map[string]string            `json:"resumeHashById"`
	Participants      map[string]ParticipantDetail `json:"participants"`
	NegotiationTopics map[string]NegotiationTopic  `json:"negotiation_topics"`
	Addresses         map[string]interface{}       `json:"addresses"`
	TestSolutions     map[string]interface{}       `json:"test_solutions"`
	FileInfoByUpload  map[string]interface{}       `json:"file_info_by_upload_ids"`
	EmployerAssistant map[string]interface{}       `json:"employer_assistant"`
}

type ChatDetailVacancy struct {
	WorkSchedule            string              `json:"@workSchedule"`
	ShowContact             bool                `json:"@showContact"`
	ResponseLetterRequired  bool                `json:"@responseLetterRequired"`
	VacancyID               int64               `json:"vacancyId"`
	Name                    string              `json:"name"`
	Company                 ChatDetailCompany   `json:"company"`
	Compensation            Compensation        `json:"compensation"`
	PublicationTime         CustomTime          `json:"publicationTime"`
	Area                    Area                `json:"area"`
	AcceptTemporary         bool                `json:"acceptTemporary"`
	CreationSite            string              `json:"creationSite"`
	CreationSiteID          int                 `json:"creationSiteId"`
	DisplayHost             string              `json:"displayHost"`
	LastChangeTime          CustomTime          `json:"lastChangeTime"`
	CreationTime            time.Time           `json:"creationTime"`
	CanBeShared             bool                `json:"canBeShared"`
	EmployerManager         interface{}         `json:"employerManager"`
	InboxPossibility        bool                `json:"inboxPossibility"`
	ChatWritePossibility    string              `json:"chatWritePossibility"`
	Notify                  bool                `json:"notify"`
	Links                   Links               `json:"links"`
	AcceptIncompleteResumes bool                `json:"acceptIncompleteResumes"`
	DriverLicenseTypes      []interface{}       `json:"driverLicenseTypes"`
	Languages               []interface{}       `json:"languages"`
	WorkingDays             []interface{}       `json:"workingDays"`
	WorkingTimeIntervals    []interface{}       `json:"workingTimeIntervals"`
	WorkingTimeModes        []interface{}       `json:"workingTimeModes"`
	VacancyProperties       VacancyProperties   `json:"vacancyProperties"`
	VacancyPlatforms        []string            `json:"vacancyPlatforms"`
	ProfessionalRoleIds     ProfessionalRoleIDs `json:"professionalRoleIds"`
	WorkExperience          string              `json:"workExperience"`
	Employment              Employment          `json:"employment"`
	ClosedForApplicants     bool                `json:"closedForApplicants"`
	UserTestPresent         bool                `json:"userTestPresent"`
	EmploymentForm          string              `json:"employmentForm"`
	FlyInFlyOutDurations    []interface{}       `json:"flyInFlyOutDurations"`
	Internship              bool                `json:"internship"`
	NightShifts             bool                `json:"nightShifts"`
	WorkFormats             []string            `json:"workFormats"`
	WorkScheduleByDays      []string            `json:"workScheduleByDays"`
	WorkingHours            []string            `json:"workingHours"`
	ExperimentalModes       []string            `json:"experimentalModes"`
	AcceptLaborContract     bool                `json:"acceptLaborContract"`
	CivilLawContracts       []interface{}       `json:"civilLawContracts"`
	AutoResponse            AutoResponse        `json:"autoResponse"`
	InclusivenessTypes      []interface{}       `json:"inclusivenessTypes"`
}

// UnmarshalJSON decodes a chat vacancy leniently.
//
// The vacancy resource is a trimmed copy of the vacancy payload and hh.ru
// changes the shape of its fields over time: "professionalRoleIds" used to be
// wrapped objects and is now an array of numbers, "employment" used to be an
// object ({"@type": ...}) and is now a plain string. A single such mismatch used
// to abort decoding of the whole resources block, so the strict decode is
// retried field by field and fields with an unexpected shape are skipped while
// the rest of the vacancy (name, links, company, compensation) is preserved.
func (vacancy *ChatDetailVacancy) UnmarshalJSON(data []byte) error {
	type plain ChatDetailVacancy
	var strict plain
	if err := json.Unmarshal(data, &strict); err == nil {
		*vacancy = ChatDetailVacancy(strict)
		return nil
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}

	*vacancy = ChatDetailVacancy{}
	target := reflect.ValueOf(vacancy).Elem()
	targetType := target.Type()
	for i := 0; i < targetType.NumField(); i++ {
		name := strings.Split(targetType.Field(i).Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		raw, ok := fields[name]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, target.Field(i).Addr().Interface()); err != nil {
			if logger != nil {
				logger.Debug("vacancy field %q has unexpected shape, ignored: %v", name, err)
			}
		}
	}

	return nil
}

type ChatDetailCompany struct {
	ShowSimilarVacancies      bool   `json:"@showSimilarVacancies"`
	Trusted                   bool   `json:"@trusted"`
	Category                  string `json:"@category"`
	CountryID                 int    `json:"@countryId"`
	State                     string `json:"@state"`
	ID                        int64  `json:"id"`
	Name                      string `json:"name"`
	VisibleName               string `json:"visibleName"`
	Logos                     Logos  `json:"logos"`
	EmployerOrganizationForm  int    `json:"employerOrganizationFormId"`
	ShowOrganizationForm      bool   `json:"showOrganizationForm"`
	Badges                    Badges `json:"badges"`
	CompanySiteURL            string `json:"companySiteUrl"`
	AccreditedITEmployer      bool   `json:"accreditedITEmployer"`
	EmployerOnAdditionalCheck bool   `json:"employerOnAdditionalCheck"`
}

type Logos struct {
	Logo []LogoItem `json:"logo"`
}

type LogoItem struct {
	Type string `json:"@type"`
	URL  string `json:"@url"`
}

type Badges struct {
	Badge []BadgeItem `json:"badge"`
}

type BadgeItem struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	URL         string `json:"url"`
}

// decodeCollection decodes a hh.ru collection that may arrive in one of the
// following shapes:
//
//	{"logo": [{...}, {...}]} // canonical wrapper object
//	[{...}, {...}]           // bare array, seen in some responses
//	{...}                    // single item without a wrapper
//	null                     // absent value
//
// hh.ru is not consistent here: for example "company.logos" is an object for
// most employers but an array for some of them, which used to abort decoding of
// the whole chat.
func decodeCollection[T any](data []byte, key string) ([]T, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil, nil
	}

	switch data[0] {
	case '[':
		var items []T
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, err
		}
		return items, nil

	case '{':
		var wrapper map[string]json.RawMessage
		if err := json.Unmarshal(data, &wrapper); err != nil {
			return nil, err
		}

		raw, wrapped := wrapper[key]
		if !wrapped {
			// No wrapper key: the object is the item itself.
			var item T
			if err := json.Unmarshal(data, &item); err != nil {
				return nil, err
			}
			return []T{item}, nil
		}
		return decodeCollection[T](raw, key)

	default:
		return nil, fmt.Errorf("unexpected %q payload: %s", key, string(data))
	}
}

func (l *Logos) UnmarshalJSON(data []byte) error {
	items, err := decodeCollection[LogoItem](data, "logo")
	if err != nil {
		return err
	}
	l.Logo = items
	return nil
}

func (b *Badges) UnmarshalJSON(data []byte) error {
	items, err := decodeCollection[BadgeItem](data, "badge")
	if err != nil {
		return err
	}
	b.Badge = items
	return nil
}

// type Compensation struct {
// 	NoCompensation interface{} `json:"noCompensation"`
// }

type CustomTime struct {
	Timestamp int64     `json:"@timestamp"`
	Value     time.Time `json:"$"`
}

type Area struct {
	ID   int64  `json:"@id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type Links struct {
	Desktop string `json:"desktop"`
	Mobile  string `json:"mobile"`
}

type VacancyProperties struct {
	Properties       []PropertyBlock  `json:"properties"`
	CalculatedStates CalculatedStates `json:"calculatedStates"`
}

type PropertyBlock struct {
	Property []PropertyItem `json:"property"`
}

type PropertyItem struct {
	ID             int64        `json:"id"`
	PropertyType   string       `json:"propertyType"`
	Defining       bool         `json:"defining,omitempty"`
	Classifying    bool         `json:"classifying,omitempty"`
	Bundle         string       `json:"bundle"`
	PropertyWeight int          `json:"propertyWeight"`
	Parameters     []ParamBlock `json:"parameters"`
	StartTimeIso   time.Time    `json:"startTimeIso"`
	EndTimeIso     time.Time    `json:"endTimeIso"`
}

type ParamBlock struct {
	Parameter []ParamItem `json:"parameter"`
}

type ParamItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type CalculatedStates struct {
	HH StateDetail `json:"HH"`
	ZP StateDetail `json:"ZP"`
}

type StateDetail struct {
	Advertising           bool     `json:"advertising"`
	Anonymous             bool     `json:"anonymous"`
	CrosspostedTo         []string `json:"crosspostedTo,omitempty"`
	CrosspostedFrom       string   `json:"crosspostedFrom,omitempty"`
	FilteredPropertyNames []string `json:"filteredPropertyNames"`
	Free                  bool     `json:"free"`
	Optimum               bool     `json:"optimum"`
	OptionPremium         bool     `json:"optionPremium"`
	PayForPerformance     bool     `json:"payForPerformance"`
	Premium               bool     `json:"premium"`
	Standard              bool     `json:"standard"`
	StandardPlus          bool     `json:"standardPlus"`
	TranslationKeys       []string `json:"translationKeys"`
}

// ProfessionalRoleIDs is the "professionalRoleIds" field of a chat vacancy.
//
// hh.ru usually sends a plain array of numeric ids (e.g. [11, 12]), but some
// payloads wrap every id into an object ({"professionalRoleId": [11]}). Both
// shapes are accepted, and anything else is ignored instead of failing the
// whole vacancy: resources are only used for display, so dropping one field is
// better than dropping the entire vacancy block.
type ProfessionalRoleIDs []int

func (ids *ProfessionalRoleIDs) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*ids = nil
		return nil
	}

	var numbers []int
	if err := json.Unmarshal(data, &numbers); err == nil {
		*ids = numbers
		return nil
	}

	var wrapped []struct {
		ProfessionalRoleId []int `json:"professionalRoleId"`
	}
	if err := json.Unmarshal(data, &wrapped); err == nil {
		flat := make(ProfessionalRoleIDs, 0, len(wrapped))
		for _, item := range wrapped {
			flat = append(flat, item.ProfessionalRoleId...)
		}
		*ids = flat
		return nil
	}

	// Unknown shape: keep the vacancy decodable, just drop the role ids.
	*ids = nil
	return nil
}

// Employment is the vacancy "employment" field. hh.ru sends it either as a plain
// enum string ("FULL", "PART", ...) or as an object ({"@type": "FULL"}).
type Employment struct {
	Type string `json:"@type"`
}

func (e *Employment) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		e.Type = ""
		return nil
	}

	var enum string
	if err := json.Unmarshal(data, &enum); err == nil {
		e.Type = enum
		return nil
	}

	type plain Employment
	var obj plain
	if err := json.Unmarshal(data, &obj); err == nil {
		*e = Employment(obj)
		return nil
	}

	// Unknown shape: keep the vacancy decodable, just drop the value.
	e.Type = ""
	return nil
}

type AutoResponse struct {
	AcceptAutoResponse bool `json:"acceptAutoResponse"`
}

type Resume struct {
	Hash         string      `json:"hash"`
	ID           int64       `json:"id"`
	UserID       int64       `json:"userId"`
	Title        string      `json:"title"`
	HiddenFields []string    `json:"hiddenFields"`
	Gender       string      `json:"gender"`
	Phone        []PhoneItem `json:"phone"`
}

type PhoneItem struct {
	Type             string      `json:"type"`
	Country          string      `json:"country"`
	City             string      `json:"city"`
	Number           string      `json:"number"`
	Formatted        string      `json:"formatted"`
	Raw              string      `json:"raw"`
	Verified         bool        `json:"verified"`
	NeedVerification bool        `json:"needVerification"`
	Comment          interface{} `json:"comment"`
}

type ParticipantDetail struct {
	ID               int64         `json:"id"`
	ExternalID       string        `json:"externalId"`
	Type             string        `json:"type"`
	IsCurrentUser    bool          `json:"isCurrentUser"`
	Key              string        `json:"key"`
	Display          UserDisplay   `json:"display"`
	EmployerManager  int64         `json:"employerManagerId,omitempty"`
	LastActivityTime DateTimeBlock `json:"lastActivityTime"`
	OnlineUntilTime  DateTimeBlock `json:"onlineUntilTime"`
	EntityID         int64         `json:"entityId"`
	Role             UserRole      `json:"role"`
}

type UserDisplay struct {
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
}

type DateTimeBlock struct {
	DateTime time.Time `json:"dt"`
}

type UserRole struct {
	Name    string `json:"name"`
	Display string `json:"display"`
}

type NegotiationTopic struct {
	TopicID               int64  `json:"topicId"`
	VacancyID             int64  `json:"vacancyId"`
	ResumeID              int64  `json:"resumeId"`
	InitialTopicType      string `json:"initialTopicType"`
	CurrentTopicType      string `json:"currentTopicType"`
	InitialApplicantState string `json:"initialApplicantState"`
	CurrentApplicantState string `json:"currentApplicantState"`
}

type MissingResources struct {
	Vacancies         interface{} `json:"vacancies"`
	Employers         interface{} `json:"employers"`
	Resumes           interface{} `json:"resumes"`
	Participants      interface{} `json:"participants"`
	NegotiationTopics interface{} `json:"negotiation_topics"`
	Addresses         interface{} `json:"addresses"`
	TestSolutions     interface{} `json:"test_solutions"`
	FileUploadIDs     interface{} `json:"file_upload_ids"`
}

type ChatDisplay struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Icon     string `json:"icon"`
}

type ChatStates struct {
	WriteMessageState     StateAllowed `json:"writeMessageState"`
	ResponseReminderState StateAllowed `json:"responseReminderState"`
	SendFileState         StateAllowed `json:"sendFileState"`
}

type StateAllowed struct {
	Allowed bool        `json:"allowed"`
	Reasons []string    `json:"reasons,omitempty"`
	Reason  interface{} `json:"reason,omitempty"`
}

type Suggestions struct {
	UUID              string            `json:"uuid"`
	SuggestionOptions SuggestionOptions `json:"suggestionOptions"`
}

type SuggestionOptions struct {
	Options []interface{} `json:"options"`
}

type ChatDisplayInfo struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Icon     string `json:"icon,omitempty"`
}

type ChatsResources struct {
	Vacancies           map[string]ChatVacancyResource      `json:"vacancies"`
	Employers           map[string]json.RawMessage          `json:"employers"`
	Resumes             map[string]ChatResumeResource       `json:"resumes"`
	ResumeHashById      map[string]string                   `json:"resumeHashById"`
	Participants        map[string]json.RawMessage          `json:"participants"`
	NegotiationTopics   map[string]ChatNegotiationTopic     `json:"negotiation_topics"`
	Addresses           map[string]json.RawMessage          `json:"addresses"`
	TestSolutions       map[string]ChatTestSolutionResource `json:"test_solutions"`
	FileInfoByUploadIds map[string]json.RawMessage          `json:"file_info_by_upload_ids"`
	EmployerAssistant   map[string]json.RawMessage          `json:"employer_assistant"`
}

type ChatResumeResource struct {
	Area             int           `json:"area"`
	LastName         string        `json:"lastName"`
	FieldsViewStatus *string       `json:"fieldsViewStatus"`
	PhotoUrls        ChatPhotoUrls `json:"photoUrls"`
	Gender           string        `json:"gender"`
	Permission       string        `json:"permission"`
	Salary           *ChatSalary   `json:"salary"`
	Title            string        `json:"title"`
	UserId           int64         `json:"userId"`
	AccessType       string        `json:"accessType"`
	FirstName        string        `json:"firstName"`
	HiddenFields     []string      `json:"hiddenFields"`
	Phone            []ChatPhone   `json:"phone"`
	MiddleName       string        `json:"middleName"`
	Id               int64         `json:"id"`
	Hash             string        `json:"hash"`
	TopicVacancyId   int64         `json:"topic_vacancy_id"`
}

type ChatPhotoUrls struct {
	Id      int64   `json:"id"`
	State   string  `json:"state"`
	Title   *string `json:"title"`
	Big     string  `json:"big"`
	Large   string  `json:"large"`
	Preview string  `json:"preview"`
	Avatar  string  `json:"avatar"`
}

type ChatSalary struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

type ChatPhone struct {
	Type             string  `json:"type"`
	Country          string  `json:"country"`
	City             string  `json:"city"`
	Number           string  `json:"number"`
	Formatted        string  `json:"formatted"`
	Raw              string  `json:"raw"`
	Verified         bool    `json:"verified"`
	NeedVerification bool    `json:"needVerification"`
	Comment          *string `json:"comment"`
}

type ChatNegotiationTopic struct {
	TopicId               int64  `json:"topicId"`
	VacancyId             int64  `json:"vacancyId"`
	ResumeId              int64  `json:"resumeId"`
	InitialTopicType      string `json:"initialTopicType"`
	CurrentTopicType      string `json:"currentTopicType"`
	InitialApplicantState string `json:"initialApplicantState"`
	CurrentApplicantState string `json:"currentApplicantState"`
}

type ChatTestSolutionResource struct {
	UidPk    int64  `json:"uidPk"`
	Score    int    `json:"score"`
	Mark     string `json:"mark"`
	Examined bool   `json:"examined"`
}

type ChatVacancyResource struct {
	VacancyID int64  `json:"vacancyId"`
	Name      string `json:"name"`

	Company struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		SiteURL string `json:"companySiteUrl,omitempty"`
		Trusted bool   `json:"trusted,omitempty"`
	} `json:"company"`
	Links        VacancyLinks  `json:"links"`
	Compensation *Compensation `json:"compensation,omitempty"`
}

type VacancyLinks struct {
	Desktop string `json:"desktop"`
	Mobile  string `json:"mobile"`
}

// HH иногда отдаёт разные формы зарплаты
type Compensation struct {
	From     *int   `json:"from,omitempty"`
	To       *int   `json:"to,omitempty"`
	Currency string `json:"currencyCode,omitempty"`
	Gross    *bool  `json:"gross,omitempty"`

	// если нет зарплаты (noCompensation)
	Raw any `json:"-"`
}

func FormatCompensation(c *Compensation) string {
	if c == nil {
		return ""
	}
	if c.Raw != nil && c.From == nil && c.To == nil {
		return ""
	}

	var fromStr, toStr string

	if c.From != nil {
		fromStr = fmt.Sprintf("%d", *c.From)
	}
	if c.To != nil {
		toStr = fmt.Sprintf("%d", *c.To)
	}

	cur := strings.TrimSpace(c.Currency)

	switch {
	case c.From != nil && c.To != nil:
		return fmt.Sprintf("%s-%s %s", fromStr, toStr, cur)

	case c.From != nil && c.To == nil:
		// "от X"
		return fmt.Sprintf("%s+ %s", fromStr, cur)

	case c.From == nil && c.To != nil:
		// "до Y"
		return fmt.Sprintf("0-%s %s", toStr, cur)

	default:
		return ""
	}
}

// ===== Chat API Methods =====
// TODO: там есть вебсокеты для получения новых сообщений в реальном времени
// GetChats returns one page of chats. Pass an empty cursor for the first page,
// then pass ChatsList.NextFrom to fetch the following page.
func (r *HHAIResponder) GetChats(cursor string) (*ChatsResponse, error) {
	token := r.XSRFToken()
	if token == "" {
		return nil, errors.New("xsrf token not found")
	}
	headers := map[string]string{
		"Accept":           "application/json",
		"X-Requested-With": "XMLHttpRequest",
		"X-Xsrftoken":      token,
		"Referer":          r.chatURL + "/?platform=xhh&dest=iframe",
	}

	endpoint := r.chatURL + "/chatik/api/chats?filterUnread=false&filterHasTextMessage=false&do_not_track_session_events=true"
	if cursor != "" {
		endpoint += "&from=" + url.QueryEscape(cursor)
	}

	req, err := r.buildRequest(http.MethodGet, endpoint, nil, headers)
	if err != nil {
		return nil, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return nil, err
	}

	var result ChatsResponse
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (r *HHAIResponder) GetChatData(chatID int64, applicantID int64) (*ChatDataResponse, error) {
	token := r.XSRFToken()
	if token == "" {
		return nil, errors.New("xsrf token not found")
	}
	headers := map[string]string{
		"Accept":           "application/json",
		"X-Requested-With": "XMLHttpRequest",
		"X-Xsrftoken":      token,
		"Referer":          fmt.Sprintf("%s/chat/%d", r.chatURL, chatID),
	}

	endpoint := fmt.Sprintf(
		"%s/chatik/api/chat_data?chatId=%d&applicantId=%d&do_not_track_session_events=true",
		r.chatURL,
		chatID,
		applicantID,
	)

	req, err := r.buildRequest(http.MethodGet, endpoint, nil, headers)
	if err != nil {
		return nil, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return nil, err
	}

	return decodeChatDataResponse(resp.Body)
}

// decodeChatDataResponse decodes the /chatik/api/chat_data payload.
//
// hh.ru periodically changes the shape of the nested resources (for example
// "company.logos" arrives as a JSON array instead of an object), and a single
// unexpected field used to abort decoding of the whole chat. Messages, chat
// states and display info stay usable in that case, so the decode is retried
// without resources instead of dropping the chat entirely.
func decodeChatDataResponse(body []byte) (*ChatDataResponse, error) {
	var result ChatDataResponse
	err := json.Unmarshal(body, &result)
	if err == nil {
		return &result, nil
	}

	var lenient struct {
		Chat             ChatDetail       `json:"chat"`
		MissingResources MissingResources `json:"missingResources"`
		Display          ChatDisplay      `json:"display"`
		ChatStates       ChatStates       `json:"chatStates"`
		Suggestions      Suggestions      `json:"suggestions"`
		HasButtons       bool             `json:"hasMessagesWithTextButtons"`
		CallAvailable    bool             `json:"callAvailable"`
		TopicStates      interface{}      `json:"negotiationTopicsAvailableStates"`
	}
	if lenientErr := json.Unmarshal(body, &lenient); lenientErr != nil {
		// The chat itself is broken, so the resources are not the issue.
		return nil, err
	}

	// Resources are only used for display purposes and are not needed to read
	// messages, so an unexpected shape must not block the whole chat.
	if logger != nil {
		logger.Debug("chat_data resources skipped, unexpected shape: %v", err)
	}

	return &ChatDataResponse{
		Chat:             lenient.Chat,
		MissingResources: lenient.MissingResources,
		Display:          lenient.Display,
		ChatStates:       lenient.ChatStates,
		Suggestions:      lenient.Suggestions,
		HasButtons:       lenient.HasButtons,
		CallAvailable:    lenient.CallAvailable,
		TopicStates:      lenient.TopicStates,
	}, nil
}

func generateUUIDv4() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4],
		b[4:6],
		b[6:8],
		b[8:10],
		b[10:16],
	), nil
}

func (r *HHAIResponder) SendChatMessage(chatID int64, text string) (map[string]any, error) {
	token := r.XSRFToken()
	if token == "" {
		return nil, errors.New("xsrf token not found")
	}

	uuid, err := generateUUIDv4()
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"chatId":         chatID,
		"text":           text,
		"idempotencyKey": uuid,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	headers := map[string]string{
		"Content-Type":     "application/json",
		"Accept":           "application/json",
		"X-Requested-With": "XMLHttpRequest",
		"X-Xsrftoken":      token,
		"Referer":          r.chatURL + "/?platform=xhh&dest=iframe",
	}

	req, err := r.buildRequest(
		http.MethodPost,
		r.chatURL+"/chatik/api/send",
		bytes.NewReader(body),
		headers,
	)
	if err != nil {
		return nil, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return nil, err
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return nil, err
	}
	if _, hasErr := result["error"]; hasErr {
		return nil, fmt.Errorf("Send chat message error: %v", result)
	}
	return result, nil
}

func (r *HHAIResponder) LeaveChat(chatId int64) (map[string]any, error) {
	token := r.XSRFToken()
	if token == "" {
		return nil, errors.New("xsrf token not found")
	}

	payload := map[string]any{
		"chatId": chatId,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	headers := map[string]string{
		"Accept":            "application/json",
		"Content-Type":      "application/json",
		"Referer":           fmt.Sprintf("%s/chat/%d", r.chatURL, chatId),
		"X-Requested-With":  "XMLHttpRequest",
		"X-Xsrftoken":       token,
		"X-hhtmFrom":        "resume",
		"X-hhtmFromLabel":   "resume",
		"X-hhtmSource":      "app",
		"X-hhtmSourceLabel": "resume",
	}

	req, err := r.buildRequest(http.MethodPost, r.chatURL+"/chatik/api/leave", bytes.NewReader(body), headers)
	if err != nil {
		return nil, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return nil, err
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return nil, err
	}
	return result, nil
}

type ChatToReply struct {
	ChatId              int64
	ContactName         string
	ReplyToMessage      string
	VacancyName         string
	VacancyURL          string
	CompanyName         string
	VacancyCompensation string
	ReplyOptions        []string
	ResumeID            int64
	ResumeHash          string
	ResumeTitle         string
	ResumeExperience    string
	ApplicantId         int64
	FirstName           string
	LastName            string
	Salary              string
	Skills              string
	IsDiscard           bool
}

func (r *HHAIResponder) getChatsAwaitingReply(maxPages int) ([]ChatToReply, error) {
	resume := r.GetCurrentResume()
	if resume == nil {
		return nil, errors.New("resume not found")
	}

	var results []ChatToReply
	cursor := ""
	seen := make(map[int64]bool)

	// ЭТАП 1: Загрузка и первичная фильтрация чатов.
	// hh.ru отдаёт чаты страницами и вместо page/per_page/pages возвращает только
	// непрозрачный курсор nextFrom, поэтому листаем по курсору (параметр from),
	// пока страницы не закончатся либо не достигнем лимита maxPages.
	for page := 0; page < maxPages; page++ {
		chatsResponse, err := r.GetChats(cursor)
		if err != nil {
			return nil, err
		}

		chats := chatsResponse.Chats

		logger.Debug("chats page %d: items=%d found=%d", page, len(chats.Items), chats.Found)

		if len(chats.Items) == 0 {
			logger.Warn("Empty chat list!")
			break
		}

		for _, chat := range chats.Items {
			if seen[chat.Id] {
				continue
			}
			seen[chat.Id] = true

			if slices.Contains(r.ignoredChats, chat.Id) {
				logger.Debug("Skip chat #%d: in ignored list", chat.Id)
				continue
			}

			// Общение со всем резюме пусть
			// Последнее сообщение свое
			// if len(chat.Resources.Resume) == 0 || !slices.Contains(chat.Resources.Resume, resumeId) {
			// 	continue
			// }

			last := chat.LastMessage

			if last == nil {
				logger.Debug("Skip chat #%d: no last message", chat.Id)
				continue
			}

			// На старые чаты не отвечаем (по умолчанию старше 3-х дней).
			if time.Since(last.CreationTime) > r.chatAgeLimit {
				logger.Debug("Stop: chat #%d last message older than %s (%s)", chat.Id, r.chatAgeLimit, last.CreationTime)
				return results, nil
			}

			// Пропускаем чаты, где соискатель писал последним
			participantId, _ := strconv.ParseInt(last.ParticipantID, 10, 64)
			if r.userId == participantId {
				logger.Debug("Skip chat #%d without response", chat.Id)
				continue
			}

			if last.Text == botRecruiterAnswer {
				logger.Debug("Skip chat #%d: bot recruiter answer", chat.Id)
				continue
			}

			if len(chat.Resources.Vacancy) == 0 || len(chat.Resources.Resume) == 0 {
				continue
			}

			vacancy, vacancyExists := chatsResponse.Resources.Vacancies[chat.Resources.Vacancy[0]]
			if !vacancyExists {
				logger.Debug("Skip chat #%d: vacancy %v not found in resources",
					chat.Id, chat.Resources.Vacancy)
				continue
			}

			var options []string
			if chat.LastMessage.Actions != nil {
				for _, button := range chat.LastMessage.Actions.TextButtons {
					options = append(options, button.Text)
				}
			}

			// В принципе можно сделать общение во всех чатах, но сейчас под резюме
			// сделано
			chatInfo := ChatToReply{
				ChatId:              chat.Id,
				ContactName:         last.ParticipantDisplay.Name,
				ReplyToMessage:      last.Text,
				ReplyOptions:        options,
				VacancyName:         vacancy.Name,
				VacancyURL:          vacancy.Links.Desktop,
				CompanyName:         vacancy.Company.Name,
				VacancyCompensation: strings.Replace(FormatCompensation(vacancy.Compensation), "RUR", "руб", 1),
				ApplicantId:         r.userId,
				FirstName:           r.firstName,
				LastName:            r.lastName,
				ResumeExperience:    r.resumeExperience,
				ResumeID:            resume.Id,
				ResumeHash:          resume.Hash,
				ResumeTitle:         resume.Title,
				Skills:              resume.Skills,
				Salary:              resume.Salary,
			}

			if last.WorkflowTransition != nil && last.WorkflowTransition.ApplicantState == "DISCARD" {
				chatInfo.IsDiscard = true
			}

			//logger.Debug("append chat #%d", chat.ID)
			results = append(results, chatInfo)
		}

		if chats.NextFrom == "" || chats.NextFrom == cursor {
			break
		}
		cursor = chats.NextFrom
	}

	return results, nil
}

// ===== Auto Chat Responder =====
func JoinChatMessages(response *ChatDataResponse) string {
	var sb strings.Builder
	items := response.Chat.Messages.Items

	for _, msg := range items {
		timeStr := msg.CreationTime.Format("2006-01-02 15:04:05")
		author := msg.ParticipantDisplay.Name

		sb.WriteString(fmt.Sprintf("[%s] %s\n", timeStr, author))
		if msg.Text != "" {
			sb.WriteString(strings.TrimSpace(msg.Text))
			sb.WriteString("\n")
		}

		sb.WriteString("---\n")
	}

	return sb.String()
}

func (r *HHAIResponder) AutoRespondChats() error {
	chatsToReply, err := r.getChatsAwaitingReply(r.maxChatPages)
	if err != nil {
		return fmt.Errorf("load chats error: %v", err)
	}

	logger.Debug("total chats to reply: %d", len(chatsToReply))

	// ЭТАП 2: Обработка собранных чатов
	for _, chatToReply := range chatsToReply {

		if chatToReply.IsDiscard {
			logger.Debug("Skip and leave chat with discard: %d", chatToReply.ChatId)
			r.LeaveChat(chatToReply.ChatId)
			continue
		}

		systemPrompt := r.prompts.Chat(ChatPromptData{
			FirstName:   chatToReply.FirstName,
			LastName:    chatToReply.LastName,
			ResumeTitle: chatToReply.ResumeTitle,
			Salary:      chatToReply.Salary,
			Skills:      chatToReply.Skills,
			Experience:  chatToReply.ResumeExperience,
			Contacts:    strings.TrimSpace(r.contacts),
			GithubURL:   r.githubURL,
			Extra:       strings.TrimSpace(r.extraChatReplyPrompt),
		})

		temperature := 0.5
		var chatHistory string
		if len(chatToReply.ReplyOptions) > 0 {
			// Работодатель предлагает готовые варианты ответа — отвечаем строго ими.
			temperature = 0.1
		} else {
			chatDataResponse, err := r.GetChatData(chatToReply.ChatId, chatToReply.ApplicantId)
			if err != nil {
				logger.Warn("Can't load messages from chat #%d: %v", chatToReply.ChatId, err)
				continue
			}
			// Свинья запретила ей писать
			if !chatDataResponse.ChatStates.WriteMessageState.Allowed || len(chatDataResponse.Chat.Messages.Items) >= 20 {
				logger.Debug("Ignore chat #%d", chatDataResponse.Chat.ID)
				r.ignoredChats = append(r.ignoredChats, chatToReply.ChatId)
				continue
			}

			chatHistory = JoinChatMessages(chatDataResponse)
		}

		userPrompt := r.prompts.ChatUser(ChatUserPromptData{
			Message:      strings.TrimSpace(chatToReply.ReplyToMessage),
			ReplyOptions: chatToReply.ReplyOptions,
			VacancyName:  chatToReply.VacancyName,
			Salary:       chatToReply.VacancyCompensation,
			CompanyName:  chatToReply.CompanyName,
			ContactName:  chatToReply.ContactName,
			GithubURL:    r.githubURL,
			ChatHistory:  chatHistory,
			Contacts:     strings.TrimSpace(r.contacts),
			Extra:        strings.TrimSpace(r.extraChatReplyPrompt),
		})

		reply, err := r.ai.Chat(systemPrompt, userPrompt, 512, temperature)
		if err != nil {
			logger.Warn("Can't generate reply for chat #%d: %v", chatToReply.ChatId, err)
			continue
		}
		if strings.TrimSpace(reply) == "" {
			logger.Warn("AI returned an empty reply for chat #%d", chatToReply.ChatId)
			continue
		}

		logger.Debug("Reply to chat #%d:\n%s\n%s", chatToReply.ChatId, chatToReply.ReplyToMessage, reply)

		if _, err := r.SendChatMessage(chatToReply.ChatId, reply); err != nil {
			logger.Error("Failed reply to chat #%d: %v", chatToReply.ChatId, err)

			r.writeEvent(ErrorResult{
				Type: "chat_reply_error",
				Context: map[string]any{
					"chat_id":      chatToReply.ChatId,
					"resume":       chatToReply.ResumeHash,
					"resume_title": chatToReply.ResumeTitle,
				},
				Error: err.Error(),
				Time:  time.Now(),
			})

			logger.Debug("Ignore chat: %d", chatToReply.ChatId)
			r.ignoredChats = append(r.ignoredChats, chatToReply.ChatId)
			continue
		}

		logger.Info("Auto-replied in chat %d", chatToReply.ChatId)

		r.writeEvent(ChatResult{
			Type:        "chat_reply",
			Resume:      chatToReply.ResumeHash,
			ResumeTitle: chatToReply.ResumeTitle,
			ChatId:      chatToReply.ChatId,
			EmployerMsg: chatToReply.ReplyToMessage,
			Reply:       reply,
			SentAt:      time.Now(),
		})
	}

	return nil
}

// buildReadableTestSolutions converts test tasks and AI answers to human-readable question/answer pairs
func buildReadableTestSolutions(tasks []Task, answers map[int]SolutionFields) []QAPair {
	var result []QAPair
	for _, task := range tasks {
		ans, ok := answers[task.ID]
		if !ok {
			continue
		}

		var answerText string
		if ans.HasChoice {
			for _, sol := range task.CandidateSolutions {
				if id, err := strconv.Atoi(sol.ID); err == nil && id == ans.SolutionID {
					answerText = sol.Text
					break
				}
			}
		} else {
			answerText = ans.TextSolution
		}

		result = append(result, QAPair{
			Question: task.Description,
			Answer:   answerText,
		})
	}
	return result
}

type HHResponse struct {
	Status int
	URL    *url.URL
	Body   []byte
}

type HHAIResponder struct {
	ctx                     context.Context
	baseURL                 *url.URL
	searchParams            url.Values
	searchEnabled           bool
	cookiesPath             string
	maxResponses            int
	client                  *http.Client
	jar                     *MemoryPersistentJar
	requester               *HHRequester
	resumeHash              string
	resumeExperience        string
	latestResumeHash        string
	resumes                 []ResumeItem
	userId                  int64
	firstName               string
	middleName              string
	lastName                string
	email                   string
	ai                      *AIClient
	prompts                 *PromptManager
	extraLetterPrompt       string
	extraTestSolutionPrompt string
	contacts                string
	githubURL               string
	outputPath              string
	forceLetter             bool
	extraChatReplyPrompt    string
	chatInterval            time.Duration
	maxChatPages            int
	chatAgeLimit            time.Duration
	chatURL                 string
	resumeProfileFrontURL   string
	ignoredChats            []int64

	eventWriter io.Writer
	eventMu     sync.Mutex
}

type HHRequester struct {
	ctx       context.Context
	client    *http.Client
	interval  time.Duration
	mu        sync.Mutex
	lastStart time.Time
}

func NewHHRequester(ctx context.Context, client *http.Client, interval time.Duration) *HHRequester {
	return &HHRequester{
		ctx:      ctx,
		client:   client,
		interval: interval,
	}
}

func cookieNames(req *http.Request) string {
	names := make([]string, 0, len(req.Cookies()))
	for _, c := range req.Cookies() {
		names = append(names, c.Name)
	}
	return strings.Join(names, ",")
}

func (r *HHRequester) Do(req *http.Request) (*HHResponse, error) {
	// Rate limiting
	r.mu.Lock()
	if !r.lastStart.IsZero() {
		wait := time.Until(r.lastStart.Add(r.interval))
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-r.ctx.Done():
				timer.Stop()
				r.mu.Unlock()
				return nil, r.ctx.Err()
			}
		}
	}
	r.lastStart = time.Now()
	r.mu.Unlock()

	// Execute request
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Read body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	logger.Debug("REQ  %s %s cookies=[%s]", req.Method, req.URL.String(), cookieNames(req))
	logger.Debug("RESP %d %s final_url=%s cookies=[%s]", resp.StatusCode, req.Method, resp.Request.URL.String(), cookieNames(resp.Request))
	if resp.StatusCode == http.StatusForbidden {
		logger.Debug("RESP 403 body prefix: %.300s", string(body))
	}

	return &HHResponse{
		Status: resp.StatusCode,
		URL:    req.URL,
		Body:   body,
	}, nil
}

type AIClient struct {
	ctx      context.Context
	baseURL  string
	model    string
	apiKey   string
	attempts int
	client   *http.Client
}

type AIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatCompletionRequest struct {
	Model       string      `json:"model"`
	Messages    []AIMessage `json:"messages"`
	Stream      bool        `json:"stream"`
	MaxTokens   int         `json:"max_tokens,omitempty"`
	Temperature float64     `json:"temperature,omitempty"`
}

type ChatCompletionResponse struct {
	Choices []ChatCompletionChoice `json:"choices"`
}

type ChatCompletionChoice struct {
	Message AIMessage `json:"message"`
}

type AccountInfo struct {
	FirstName  string `json:"firstName"`
	MiddleName string `json:"middleName"`
	LastName   string `json:"lastName"`
	Email      string `json:"email"`
}

type ResumeTitle struct {
	String string `json:"string"`
}

type ResumeItem struct {
	Id     int64
	Hash   string
	Title  string
	Skills string
	Area   string
	Salary string
}

// profileResume mirrors one item of the applicantResumes list embedded in the
// hh.ru page state.
type profileResume struct {
	Attributes struct {
		Id   string `json:"id"`
		Hash string `json:"hash"`
		User string `json:"user"`
	} `json:"_attributes"`
	Title []struct {
		String string `json:"string"`
	} `json:"title"`
	Salary []struct {
		Amount   int    `json:"amount"`
		Currency string `json:"currency"`
	} `json:"salary"`
	Area []struct {
		Title string `json:"title"`
	} `json:"area"`
	KeySkills []struct {
		String string `json:"string"`
	} `json:"keySkills"`
}

// profileConfig mirrors the parts of the hh.ru page config the app needs.
type profileConfig struct {
	StaticHost                 string `json:"staticHost"`
	ApiXhhHost                 string `json:"apiXhhHost"`
	HhcdnHost                  string `json:"hhcdnHost"`
	ImageResizingCdnHost       string `json:"imageResizingCdnHost"`
	DevBuildNotifyEnabled      bool   `json:"devBuildNotifyEnabled"`
	ExternalMicroFrontendHosts struct {
		ApplicantServicesFront string `json:"applicant-services-front"`
		EmployerReviewsFront   string `json:"employer-reviews-front"`
		Chatik                 string `json:"chatik"`
		SkillsFront            string `json:"skills-front"`
		SupportFront           string `json:"support-front"`
		ResumeProfileFront     string `json:"resume-profile-front"`
		BrandingFront          string `json:"branding-front"`
		WebcallFront           string `json:"webcall-front"`
		MentorsFront           string `json:"mentors-front"`
		CareerPlatformFront    string `json:"career-platform-front"`
	} `json:"externalMicroFrontendHosts"`
}

// profileState mirrors the subset of the hh.ru page state the app needs.
type profileState struct {
	LatestResumeHash  string          `json:"latestResumeHash"`
	UserId            string          `json:"userId"`
	ApplicantResumes  []profileResume `json:"applicantResumes"`
	Account           AccountInfo     `json:"account"`
	UserNotifications []struct {
		UserId int64 `json:"userId"`
	} `json:"userNotifications"`
	Config profileConfig `json:"config"`
}

type Logger struct {
	base  *log.Logger
	level LogLevel
	color bool
}

func NewLogger(output io.Writer, level LogLevel) *Logger {
	useColor := false
	if f, ok := output.(*os.File); ok {
		if fi, err := f.Stat(); err == nil {
			useColor = (fi.Mode() & os.ModeCharDevice) != 0
		}
	}
	return &Logger{
		base:  log.New(output, "", log.LstdFlags),
		level: level,
		color: useColor,
	}
}

func (l *Logger) write(level, color, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if l.color {
		l.base.Printf("%s[%s]\x1b[0m %s", color, level, msg)
		return
	}
	l.base.Printf("[%s] %s", level, msg)
}

func (l *Logger) Debug(format string, args ...any) {
	if l.level <= LevelDebug {
		l.write("DEBUG", "\x1b[34;20m", format, args...)
	}
}

func (l *Logger) Info(format string, args ...any) {
	if l.level <= LevelInfo {
		l.write("INFO", "\x1b[32;20m", format, args...)
	}
}

func (l *Logger) Warn(format string, args ...any) {
	if l.level <= LevelWarn {
		l.write("WARNING", "\x1b[33;20m", format, args...)
	}
}

func (l *Logger) Error(format string, args ...any) {
	if l.level <= LevelError {
		l.write("ERROR", "\x1b[31;20m", format, args...)
	}
}

func (r *HHAIResponder) getBaseHost() string {
	for domain, list := range r.jar.cookies {
		if domain == ".hh.ru" || strings.HasSuffix(domain, ".hh.ru") {
			for _, c := range list {
				if c.Name == "redirect_host" && c.Value != "" {
					return c.Value
				}
			}
		}
	}

	return defaultHost
}

// isVacancySearchConfigured reports whether a vacancy search target was provided
// (via -u or HH_SEARCH_URL). When it is empty the app runs in chat-only mode:
// vacancies are neither searched nor applied to.
func isVacancySearchConfigured(searchURL string) bool {
	return strings.TrimSpace(searchURL) != ""
}

// resumeSearchParams seeds the search query with the selected resume when the
// vacancy search is enabled and the URL did not already provide parameters.
// Without a search URL (chat-only mode) it returns the params untouched, so
// vacancies are never fetched just because a resume was selected.
func resumeSearchParams(searchEnabled bool, params url.Values, resumeHash string) url.Values {
	if !searchEnabled || len(params) > 0 {
		return params
	}
	result := make(url.Values)
	result.Set("resume", resumeHash)
	return result
}

func NewHHAIResponder(ctx context.Context, cfg Config) (*HHAIResponder, error) {
	var baseURL *url.URL
	var searchParams url.Values

	if strings.TrimSpace(cfg.SearchURL) != "" {
		parsed, err := url.Parse(cfg.SearchURL)
		if err != nil {
			return nil, err
		}
		if parsed.Scheme == "" || parsed.Host == "" {
			return nil, fmt.Errorf("invalid search URL: %s", cfg.SearchURL)
		}
		baseURL = &url.URL{Scheme: parsed.Scheme, Host: parsed.Host}
		q := parsed.Query()
		q.Del("page")
		searchParams = q
	}
	jar, err := NewMemoryPersistentJar(cfg.CookiesPath)
	if err != nil {
		return nil, err
	}

	client := &http.Client{
		Jar:     jar,
		Timeout: 30 * time.Second,
	}

	responder := &HHAIResponder{
		ctx:                     ctx,
		baseURL:                 baseURL,
		searchEnabled:           isVacancySearchConfigured(cfg.SearchURL),
		cookiesPath:             cfg.CookiesPath,
		maxResponses:            cfg.MaxResponses,
		client:                  client,
		jar:                     jar,
		resumeHash:              cfg.Resume,
		ai:                      NewAIClient(ctx, cfg.AIBaseURL, cfg.AIModel, cfg.AIAPIKey, cfg.AITimeout, cfg.AIConnectTimeout, cfg.AIAttempts),
		prompts:                 NewPromptManager(cfg.PromptsDir),
		extraLetterPrompt:       cfg.ExtraLetterPrompt,
		extraTestSolutionPrompt: cfg.ExtraTestSolutionPrompt,
		contacts:                cfg.Contacts,
		githubURL:               cfg.GithubURL,
		outputPath:              cfg.OutputPath,
		forceLetter:             cfg.ForceLetter,
		extraChatReplyPrompt:    cfg.ExtraChatReplyPrompt,
		chatInterval:            cfg.ChatInterval,
		maxChatPages:            cfg.MaxChatPages,
		chatAgeLimit:            cfg.ChatAgeLimit,
	}

	responder.requester = NewHHRequester(ctx, client, cfg.RequestInterval)

	// initialize event writer once
	var out io.Writer = os.Stdout
	if cfg.OutputPath != "" {
		f, err := os.OpenFile(cfg.OutputPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		out = f
	}

	responder.eventWriter = out
	responder.searchParams = searchParams

	// If baseURL not provided via -u, resolve from redirect_host cookie for .hh.ru
	if responder.baseURL == nil {
		host := responder.getBaseHost()
		responder.baseURL = &url.URL{Scheme: "https", Host: host}
	}
	logger.Debug("baseURL resolved to %s", responder.baseURL.String())

	if err := responder.LoadProfileData(); err != nil {
		return nil, err
	}

	logger.Debug("You are logged as: %s #%d", responder.GetFullName(), responder.userId)

	resumeWasSelected := responder.resumeHash != ""
	if responder.resumeHash == "" {
		responder.resumeHash = responder.latestResumeHash
	}

	resume := responder.GetCurrentResume()

	// latestResumeHash may point to a resume that is no longer listed (deleted,
	// archived, ...). When the user did not pick a resume explicitly, fall back
	// to the first available one instead of refusing to start.
	if resume == nil && !resumeWasSelected && len(responder.resumes) > 0 {
		logger.Warn("Latest resume %q not found, using %q instead", responder.resumeHash, responder.resumes[0].Hash)
		responder.resumeHash = responder.resumes[0].Hash
		resume = responder.GetCurrentResume()
	}

	if resume == nil {
		if len(responder.resumes) == 0 {
			return nil, errors.New("no resumes found for this account")
		}
		available := make([]string, 0, len(responder.resumes))
		for _, item := range responder.resumes {
			available = append(available, item.Hash)
		}
		return nil, fmt.Errorf("resume %q not found (available: %s)", responder.resumeHash, strings.Join(available, ", "))
	}

	logger.Debug("Current resume hash=%s (%s)", responder.resumeHash, resume.Title)

	resumeExperience, err := responder.GetResumeExperience()
	if err != nil {
		return nil, errors.New("can't load resume experience")
	}
	responder.resumeExperience = resumeExperience

	// Параметр resume подставляется только когда поиск включён (задан -u /
	// HH_SEARCH_URL), но сама ссылка его не содержит. Без ссылки поиска
	// приложение работает в режиме "только чаты" и вакансии не ищет.
	responder.searchParams = resumeSearchParams(responder.searchEnabled, responder.searchParams, responder.resumeHash)

	return responder, nil
}

func (r *HHAIResponder) writeEvent(v any) {
	r.eventMu.Lock()
	defer r.eventMu.Unlock()
	_ = json.NewEncoder(r.eventWriter).Encode(v)
}

func (r *HHAIResponder) ResolveURL(endpoint string) string {
	ref, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	return r.baseURL.ResolveReference(ref).String()
}

// buildRequest creates an HTTP request with standard headers
func (r *HHAIResponder) buildRequest(method, endpoint string, body io.Reader, headers map[string]string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(r.ctx, method, r.ResolveURL(endpoint), body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	// Standard headers
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", acceptLanguageHeader)
	req.Header.Set("Accept", acceptHeader)
	req.Header.Set("Sec-CH-UA", secCHUAHeader)
	req.Header.Set("Sec-CH-UA-Mobile", "?0")
	req.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")

	// Additional headers
	for key, value := range headers {
		if value != "" {
			req.Header.Set(key, value)
		}
	}

	return req, nil
}

// func (r *HHAIResponder) GetCurrentResumeTitle() string {
// 	for _, resume := range r.resumes {
// 		if resume.Hash == r.resumeHash {
// 			return resume.Title
// 		}
// 	}
// 	return ""
// }
//
// func (r *HHAIResponder) GetCurrentResumeId() int64 {
// 	for _, resume := range r.resumes {
// 		if resume.Hash == r.resumeHash {
// 			return resume.Id
// 		}
// 	}
// 	return -1
// }

func (r *HHAIResponder) GetCurrentResume() *ResumeItem {
	for _, res := range r.resumes {
		if res.Hash == r.resumeHash {
			return &res
		}
	}
	return nil
}

func (r *HHAIResponder) GetFullName() string {
	return fmt.Sprintf("%s %s", r.firstName, r.lastName)
}

func (r *HHAIResponder) XSRFToken() string {
	for _, cookie := range r.jar.Cookies(r.baseURL) {
		if cookie.Name == "_xsrf" {
			return cookie.Value
		}
	}
	return ""
}

func NewAIClient(ctx context.Context, baseURL, model, apiKey string, timeout, connectTimeout time.Duration, attempts int) *AIClient {
	if !strings.Contains(baseURL, "://") {
		baseURL = "http://" + baseURL
	}

	// connectTimeout ограничивает только установку соединения, timeout весь запрос целиком
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = connectTimeout

	return &AIClient{
		ctx:      ctx,
		baseURL:  strings.TrimRight(baseURL, "/"),
		model:    model,
		apiKey:   apiKey,
		attempts: attempts,
		client: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
	}
}

func (c *AIClient) Chat(systemPrompt, userPrompt string, maxTokens int, temperature float64) (string, error) {
	payload := ChatCompletionRequest{
		Model:       c.model,
		Messages:    []AIMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: userPrompt}},
		Stream:      false,
		MaxTokens:   maxTokens,
		Temperature: temperature,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	var lastErr error
	for attempt := 1; attempt <= c.attempts; attempt++ {
		result, err := c.getChatResponse(body)
		if err == nil {
			return result, nil
		}
		lastErr = err

		if attempt == c.attempts || c.ctx.Err() != nil {
			break
		}

		logger.Warn("AI request failed, retrying (%d/%d): %v", attempt, c.attempts, err)
		timer := time.NewTimer(aiRetryDelay)
		select {
		case <-timer.C:
		case <-c.ctx.Done():
			timer.Stop()
			return "", c.ctx.Err()
		}
	}

	return "", lastErr
}

func (c *AIClient) getChatResponse(body []byte) (string, error) {
	endpoint := c.baseURL + chatCompletionsPath
	logger.Debug("%s %s %s", http.MethodPost, endpoint, string(body))

	req, err := http.NewRequestWithContext(c.ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	logger.Debug("%d %s %s", resp.StatusCode, resp.Request.Method, resp.Request.URL.String())

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if err := c.ctx.Err(); err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ai request failed: %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}

	var result ChatCompletionResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return "", err
	}
	if len(result.Choices) == 0 {
		return "", errors.New("ai response has no choices")
	}

	return strings.TrimSpace(result.Choices[0].Message.Content), nil
}

// GenerateLetter builds a cover letter for the given vacancy using the provided
// system prompt (rendered by PromptManager).
func (c *AIClient) GenerateLetter(v Vacancy, vacancyDescription, systemPrompt string) (string, error) {
	if err := c.ctx.Err(); err != nil {
		return "", err
	}

	userPrompt := fmt.Sprintf(
		"Название вакансии: %s\nКомпания: %s\nОписание вакансии:\n%s",
		v.Name,
		v.Company.Name,
		vacancyDescription,
	)

	return c.Chat(systemPrompt, userPrompt, 512, 0.8)
}

// SolveTests answers the given tasks using the provided system prompt (rendered
// by PromptManager).
func (c *AIClient) SolveTests(tasks []Task, systemPrompt string) (map[int]SolutionFields, error) {
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, nil
	}

	tasksJSON, err := json.Marshal(tasks)
	if err != nil {
		return nil, err
	}

	userPrompt := "JSON с тестами: " + string(tasksJSON)

	response, err := c.Chat(
		systemPrompt,
		userPrompt,
		512+len(tasks)*64,
		0.2,
	)
	if err != nil {
		return nil, err
	}

	var parsed TestSolutionsResponse
	if err := parseJSON(response, &parsed); err != nil {
		logger.Warn("AI returned invalid test JSON: %s", strings.TrimSpace(response))
		return nil, err
	}
	results := make(map[int]SolutionFields, len(parsed.Solutions))

	for _, item := range parsed.Solutions {
		if item.SolutionID != nil {
			results[item.TaskID] = SolutionFields{
				SolutionID: *item.SolutionID,
				HasChoice:  true,
			}
		} else {
			results[item.TaskID] = SolutionFields{
				TextSolution: strings.TrimSpace(item.TextSolution),
			}
		}
	}

	if len(results) != len(tasks) {
		return nil, fmt.Errorf("ai returned incomplete answers: got %d, expected %d", len(results), len(tasks))
	}

	return results, nil
}

// profileStateMarkers lists the places where hh.ru embeds the page state that
// holds the applicant's resumes, in order of preference. The resume profile page
// keeps the resume list inside the ResumeProfileFront-InitialState template,
// while other layouts expose it in the global {"redirectConfig": state. Both
// layouts can also contain unrelated JSON blobs under the same markers, so every
// candidate is decoded and merged.
var profileStateMarkers = []string{
	"ResumeProfileFront-InitialState",
	`{"redirectConfig":`,
}

// loadProfileState decodes the page state embedded by hh.ru. The resume list may
// live in a different blob than the site config (the resume profile page renders
// its own micro-frontend state inside the ResumeProfileFront-InitialState
// template), so the blobs are merged: resumes come from whichever blob carries
// them, while account and config values come from the first blob providing them.
func loadProfileState(body string) (profileState, error) {
	var merged profileState
	found := false

	for _, marker := range profileStateMarkers {
		for offset := 0; ; {
			idx := strings.Index(body[offset:], marker)
			if idx == -1 {
				break
			}
			idx += offset
			offset = idx + len(marker)

			rel := strings.Index(body[idx:], "{")
			if rel == -1 {
				continue
			}

			var state profileState
			if err := json.NewDecoder(strings.NewReader(body[idx+rel:])).Decode(&state); err != nil {
				if logger != nil {
					logger.Debug("failed to parse embedded state at %q: %v", marker, err)
				}
				continue
			}
			found = true

			if len(merged.ApplicantResumes) == 0 && len(state.ApplicantResumes) > 0 {
				merged.ApplicantResumes = state.ApplicantResumes
			}
			if merged.LatestResumeHash == "" {
				merged.LatestResumeHash = state.LatestResumeHash
			}
			if merged.UserId == "" {
				merged.UserId = state.UserId
			}
			if len(merged.UserNotifications) == 0 {
				merged.UserNotifications = state.UserNotifications
			}
			if merged.Account.FirstName == "" {
				merged.Account.FirstName = state.Account.FirstName
			}
			if merged.Account.MiddleName == "" {
				merged.Account.MiddleName = state.Account.MiddleName
			}
			if merged.Account.LastName == "" {
				merged.Account.LastName = state.Account.LastName
			}
			if merged.Account.Email == "" {
				merged.Account.Email = state.Account.Email
			}
			if merged.Config.ExternalMicroFrontendHosts.Chatik == "" {
				merged.Config = state.Config
			}
		}
	}

	if !found {
		return profileState{}, errors.New("redirect config not found on page")
	}
	return merged, nil
}

// unescapeEmbeddedJSON decodes the HTML entities hh.ru uses to escape the JSON
// embedded into its pages: numeric entities ({&#34;) on some layouts and named
// entities (") on others.
func unescapeEmbeddedJSON(body string) string {
	if strings.Contains(body, "&#34;") || strings.Contains(body, "\x26quot;") {
		return html.UnescapeString(body)
	}
	return body
}

func (r *HHAIResponder) LoadProfileData() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}

	req, err := r.buildRequest(http.MethodGet, "/applicant/my_resumes", nil, nil)
	if err != nil {
		return err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return err
	}

	if resp.Status != http.StatusOK {
		return unexpectedHTTPStatus(resp.Status)
	}

	bodyText := string(resp.Body)

	bodyText = unescapeEmbeddedJSON(bodyText)

	resumesData, err := loadProfileState(bodyText)
	if err != nil {
		return err
	}

	r.latestResumeHash = resumesData.LatestResumeHash
	r.firstName = resumesData.Account.FirstName
	r.middleName = resumesData.Account.MiddleName
	r.lastName = resumesData.Account.LastName
	r.email = resumesData.Account.Email
	// The applicant's user id is exposed as userId on the resume profile page and
	// in each resume's _attributes.user; userNotifications is legacy.
	switch {
	case resumesData.UserId != "":
		if id, err := strconv.ParseInt(resumesData.UserId, 10, 64); err == nil {
			r.userId = id
		}
	case len(resumesData.UserNotifications) > 0:
		r.userId = resumesData.UserNotifications[0].UserId
	case len(resumesData.ApplicantResumes) > 0:
		if id, err := strconv.ParseInt(resumesData.ApplicantResumes[0].Attributes.User, 10, 64); err == nil {
			r.userId = id
		}
	}
	r.chatURL = resumesData.Config.ExternalMicroFrontendHosts.Chatik
	r.resumeProfileFrontURL = resumesData.Config.ExternalMicroFrontendHosts.ResumeProfileFront

	r.resumes = make([]ResumeItem, 0, len(resumesData.ApplicantResumes))
	for _, resume := range resumesData.ApplicantResumes {
		id, _ := strconv.ParseInt(resume.Attributes.Id, 10, 64)

		var title string
		if len(resume.Title) > 0 {
			title = resume.Title[0].String
		}

		var area string
		if len(resume.Area) > 0 {
			area = resume.Area[0].Title
		}

		var skills []string
		for _, skill := range resume.KeySkills {
			skills = append(skills, skill.String)
		}

		var salaryAmount int
		var salaryCurrency string
		if len(resume.Salary) > 0 {
			salaryAmount = resume.Salary[0].Amount
			salaryCurrency = resume.Salary[0].Currency
		}

		r.resumes = append(r.resumes, ResumeItem{
			Id:     id,
			Hash:   resume.Attributes.Hash,
			Title:  title,
			Area:   area,
			Skills: strings.Join(skills, ", "),
			Salary: strings.Replace(fmt.Sprintf("%d %s", salaryAmount, salaryCurrency), "RUR", "руб", 1),
		})
	}

	return nil
}

func (r *HHAIResponder) SetActiveJobSearchStatus() (bool, error) {
	if err := r.ctx.Err(); err != nil {
		return false, err
	}

	token := r.XSRFToken()
	if token == "" {
		return false, errors.New("xsrf token not found")
	}

	endpoint := fmt.Sprintf("%s/profile/shards/user_statuses/job_search_status?status=looking_for_offers", r.resumeProfileFrontURL)

	headers := map[string]string{
		"Accept":            "application/json",
		"X-hhtmSource":      "resume_list",
		"X-hhtmFrom":        "",
		"X-hhtmSourceLabel": "",
		"X-hhtmFromLabel":   "",
		"X-Requested-With":  "XMLHttpRequest",
		"X-Xsrftoken":       token,
	}

	req, err := r.buildRequest(http.MethodPost, endpoint, nil, headers)
	if err != nil {
		return false, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return false, err
	}

	if resp.Status != http.StatusOK {
		return false, unexpectedHTTPStatus(resp.Status)
	}

	return true, nil
}

func (r *HHAIResponder) GetVacancyTests(responseURL string) (map[string]VacancyTest, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}

	req, err := r.buildRequest(http.MethodGet, responseURL, nil, nil)
	if err != nil {
		return nil, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.Status != http.StatusOK {
		return nil, unexpectedHTTPStatus(resp.Status)
	}

	var tests map[string]VacancyTest
	if err := decodeEmbeddedJSON(resp.Body, `,"vacancyTests":`, &tests); err != nil {
		return nil, err
	}

	return tests, nil
}

func (r *HHAIResponder) SendResponse(payload url.Values, refererURL string) (map[string]any, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	token := r.XSRFToken()
	if token == "" {
		return nil, errors.New("xsrf token not found")
	}

	headers := map[string]string{
		"Content-Type":     "application/x-www-form-urlencoded",
		"X-Hhtmfrom":       "vacancy",
		"X-Hhtmsource":     "vacancy_response",
		"X-Requested-With": "XMLHttpRequest",
		"X-Xsrftoken":      token,
		"Referer":          refererURL,
	}

	req, err := r.buildRequest(http.MethodPost, "/applicant/vacancy_response/popup", strings.NewReader(payload.Encode()), headers)
	if err != nil {
		return nil, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return nil, err
	}

	if err := r.ctx.Err(); err != nil {
		return nil, err
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return nil, fmt.Errorf("non JSON response: %w", err)
	}
	return result, nil
}

func (r *HHAIResponder) ApplyVacancy(vacancyID int, refererURL, letter string) (map[string]any, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	token := r.XSRFToken()
	if token == "" {
		return nil, errors.New("xsrf token not found")
	}

	payload := url.Values{
		"_xsrf":            {token},
		"vacancy_id":       {strconv.Itoa(vacancyID)},
		"resume_hash":      {r.resumeHash},
		"letter":           {letter},
		"ignore_postponed": {"true"},
	}

	return r.SendResponse(payload, refererURL)
}

func (r *HHAIResponder) GetResumeExperience() (string, error) {
	if err := r.ctx.Err(); err != nil {
		return "", err
	}

	req, err := r.buildRequest(http.MethodGet, fmt.Sprintf("/resume/%s", r.resumeHash), nil, nil)
	if err != nil {
		return "", err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return "", err
	}

	if resp.Status != http.StatusOK {
		return "", unexpectedHTTPStatus(resp.Status)
	}

	bodyText := string(resp.Body)

	bodyText = unescapeEmbeddedJSON(bodyText)

	target := `{"redirectConfig":`
	idx := strings.Index(bodyText, target)
	if idx == -1 {
		return "", errors.New("redirect config not found on page")
	}

	jsonStart := bodyText[idx:]

	var cfg struct {
		ApplicantResume struct {
			Experience []struct {
				StartDate   string  `json:"startDate"`
				EndDate     *string `json:"endDate"`
				CompanyName string  `json:"companyName"`
				Position    string  `json:"position"`
				Description string  `json:"description"`
			} `json:"experience"`
		} `json:"applicantResume"`
	}

	decoder := json.NewDecoder(strings.NewReader(jsonStart))
	if err := decoder.Decode(&cfg); err != nil {
		return "", fmt.Errorf("failed to parse resume: %w", err)
	}

	var sb strings.Builder
	for i, exp := range cfg.ApplicantResume.Experience {
		// Ограничиваем описание опыта тремя последними местами работы
		if i >= 3 {
			break
		}
		if i > 0 {
			sb.WriteString("\n\n")
		}

		end := "по настоящее время"
		if exp.EndDate != nil {
			end = *exp.EndDate
		}

		sb.WriteString(html.UnescapeString(exp.Position))
		sb.WriteString("\n")
		sb.WriteString(html.UnescapeString(exp.CompanyName))
		sb.WriteString("\n")
		sb.WriteString(exp.StartDate)
		sb.WriteString(" - ")
		sb.WriteString(end)
		sb.WriteString("\n\n")
		sb.WriteString(html.UnescapeString(exp.Description))
	}

	return sb.String(), nil
}

func (r *HHAIResponder) GetVacancyDescription(vacancyId int) (string, error) {

	if err := r.ctx.Err(); err != nil {
		return "", err
	}

	req, err := r.buildRequest(http.MethodGet, fmt.Sprintf("/vacancy/%d?hhtmFrom=negotiation_list", vacancyId), nil, nil)
	if err != nil {
		return "", err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return "", err
	}

	if resp.Status != http.StatusOK {
		return "", unexpectedHTTPStatus(resp.Status)
	}

	bodyText := string(resp.Body)

	bodyText = unescapeEmbeddedJSON(bodyText)

	target := `{"redirectConfig":`
	idx := strings.Index(bodyText, target)
	if idx == -1 {
		return "", errors.New("redirect config not found on page")
	}

	jsonStart := bodyText[idx:]

	var vacancyData struct {
		VacancyView struct {
			Description string `json:"description"`
		} `json:"vacancyView"`
	}

	decoder := json.NewDecoder(strings.NewReader(jsonStart))
	if err := decoder.Decode(&vacancyData); err != nil {
		return "", fmt.Errorf("failed to parse vacancy: %w", err)
	}

	return html.UnescapeString(vacancyData.VacancyView.Description), nil
}

func (r *HHAIResponder) ApplyVacancyWithTest(vacancyId int, letter string) (map[string]any, []QAPair, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, nil, err
	}
	token := r.XSRFToken()
	if token == "" {
		return nil, nil, errors.New("xsrf token not found")
	}

	responseURL := r.ResolveURL(fmt.Sprintf("/applicant/vacancy_response?vacancyId=%d&startedWithQuestion=false&hhtmFrom=vacancy", vacancyId))
	tests, err := r.GetVacancyTests(responseURL)
	if err != nil {
		return nil, nil, err
	}

	test, ok := tests[strconv.Itoa(vacancyId)]
	if !ok {
		return nil, nil, fmt.Errorf("vacancy marked with test but no test data found for vacancy %d", vacancyId)
	}

	if len(test.Tasks) == 0 {
		return nil, nil, fmt.Errorf("vacancy marked with test but no tasks returned for vacancy %d", vacancyId)
	}

	payload := url.Values{
		"_xsrf":            {token},
		"uidPk":            {test.UIDPk},
		"guid":             {test.GUID},
		"startTime":        {test.StartTime},
		"testRequired":     {test.Required},
		"vacancy_id":       {strconv.Itoa(vacancyId)},
		"resume_hash":      {r.resumeHash},
		"ignore_postponed": {"true"},
		"incomplete":       {"false"},
		"lux":              {"true"},
		"withoutTest":      {"no"},
		"letter":           {letter},
	}
	payload.Set("mark_applicant_visible_in_vacancy_country", "false")
	payload.Set("country_ids", "[]")

	solutions, err := r.ai.SolveTests(test.Tasks, r.prompts.Solution(SolutionPromptData{
		GithubURL: r.githubURL,
		Contacts:  r.contacts,
		Extra:     r.extraTestSolutionPrompt,
	}))
	if err != nil {
		return nil, nil, fmt.Errorf("ai failed to answer test: %w", err)
	}

	if len(solutions) != len(test.Tasks) {
		return nil, nil, fmt.Errorf("incomplete test answers: got %d, expected %d", len(solutions), len(test.Tasks))
	}
	if err := r.ctx.Err(); err != nil {
		return nil, nil, err
	}

	// logger.Debug("AI answers: %v", answers)

	for _, task := range test.Tasks {
		taskID := task.ID
		fieldName := "task_" + strconv.Itoa(taskID)

		answer, ok := solutions[taskID]
		if !ok {
			return nil, nil, fmt.Errorf("ai returned no answer for task %d", taskID)
		}
		if answer.HasChoice {
			payload.Set(fieldName, strconv.Itoa(answer.SolutionID))
			continue
		}

		payload.Set(fieldName+"_text", answer.TextSolution)
	}

	respJSON, err := r.SendResponse(payload, responseURL)
	if err != nil {
		return nil, nil, err
	}

	testSolutions := buildReadableTestSolutions(test.Tasks, solutions)
	return respJSON, testSolutions, nil
}

func (r *HHAIResponder) fetchVacancyPage(page int) ([]Vacancy, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	params := cloneValues(r.searchParams)
	params.Set("page", strconv.Itoa(page))
	req, err := r.buildRequest(http.MethodGet, "/search/vacancy?"+params.Encode(), nil, nil)
	if err != nil {
		return nil, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.Status != http.StatusOK {
		return nil, unexpectedHTTPStatus(resp.Status)
	}

	var vacancies []Vacancy
	if err := decodeEmbeddedJSON(resp.Body, `,"vacancies":`, &vacancies); err != nil {
		return nil, err
	}

	return vacancies, nil
}

func (r *HHAIResponder) ApplyVacancies() error {
	resume := r.GetCurrentResume()
	if resume == nil {
		return errors.New("resume not found")
	}

	for page := 0; ; page++ {
		if r.ctx.Err() != nil {
			return r.ctx.Err()
		}

		vacancies, err := r.fetchVacancyPage(page)
		if err != nil {
			logger.Error("Failed to fetch vacancies: %v", err)
			return err
		}

		if len(vacancies) == 0 {
			break
		}

		for _, vacancy := range vacancies {
			if r.ctx.Err() != nil {
				return r.ctx.Err()
			}
			if len(vacancy.UserLabels) > 0 || vacancy.Archived || vacancy.ResponseURL != "" {
				continue
			}
			if r.maxResponses > 0 && vacancy.TotalResponsesCount > r.maxResponses {
				continue
			}

			vacancyURL, ok := vacancy.Links["desktop"]
			if !ok || vacancyURL == "" {
				logger.Warn("Vacancy %d has no desktop link", vacancy.ID)
				continue
			}

			// if responder.dryRun {
			// 	logger.Debug("Application skipped (dry-run): %s", vacancyURL)
			// 	continue
			// }

			var letter string
			if vacancy.ResponseLetterRequired || r.forceLetter {
				vacancyDescription, _ := r.GetVacancyDescription(vacancy.ID)

				if vacancyDescription == "" {
					logger.Warn("Vacancy is missing a description: %s", vacancyURL)
					continue
				}

				letter, err = r.ai.GenerateLetter(
					vacancy,
					vacancyDescription,
					r.prompts.Letter(LetterPromptData{
						FullName:    r.GetFullName(),
						ResumeTitle: resume.Title,
						Salary:      resume.Salary,
						Skills:      resume.Skills,
						Experience:  r.resumeExperience,
						Contacts:    r.contacts,
						Extra:       r.extraLetterPrompt,
					}),
				)
				if err != nil || strings.TrimSpace(letter) == "" {
					logger.Error("AI failed to generate letter for %s: %v", vacancyURL, err)
					continue
				}
				logger.Debug("Coverage letter:\n\n%s", letter)
			}

			var responseResult map[string]any
			var solutions []QAPair
			if vacancy.UserTestPresent {
				responseResult, solutions, err = r.ApplyVacancyWithTest(vacancy.ID, letter)
			} else {
				responseResult, err = r.ApplyVacancy(vacancy.ID, vacancyURL, letter)
			}

			if errVal, hasErr := responseResult["error"].(string); hasErr {
				if errVal == "negotiations-limit-exceeded" {
					logger.Warn("Negotiations limit exceeded!")
					return nil
				}

				err = fmt.Errorf("Send response error: %s", errVal)
			}

			if err != nil {
				logger.Error("Failed to send application %d: %v", vacancy.ID, err)
				r.writeEvent(ErrorResult{
					Type: "application_error",
					Context: map[string]any{
						"vacancy_id":   vacancy.ID,
						"vacancy_name": vacancy.Name,
						"url":          vacancyURL,
						"resume":       r.resumeHash,
						"resume_title": resume.Title,
					},
					Error: err.Error(),
					Time:  time.Now(),
				})
				continue
			}

			if len(solutions) > 0 {
				logger.Debug("test answers: %v", solutions)
			}

			if successStr, ok := responseResult["success"].(string); ok && successStr == "true" {
				newCount := vacancy.TotalResponsesCount + 1
				logger.Info("Application successfully sent (responses: %d): %s", newCount, vacancyURL)
				r.writeEvent(ApplyResult{
					Type:           "application",
					Resume:         r.resumeHash,
					ResumeTitle:    resume.Title,
					VacancyID:      vacancy.ID,
					URL:            vacancyURL,
					Name:           vacancy.Name,
					Letter:         letter,
					AppliedAt:      time.Now(),
					ResponsesCount: newCount,
					TestSolutions:  solutions,
				})
			} else {
				logger.Warn("Application sent but response wrong: %s", vacancyURL)
			}
		}
	}

	logger.Info("Finished processing!")
	return nil
}

func (r *HHAIResponder) SaveCookies() error {
	return r.jar.Save(r.cookiesPath)
}

// TouchResume raises (updates) resume position in search results
func (r *HHAIResponder) TouchResume() (bool, error) {
	if err := r.ctx.Err(); err != nil {
		return false, err
	}

	token := r.XSRFToken()
	if token == "" {
		return false, errors.New("xsrf token not found")
	}

	if r.resumeHash == "" {
		return false, errors.New("resume hash is empty")
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	if err := writer.WriteField("resume", r.resumeHash); err != nil {
		return false, err
	}
	if err := writer.WriteField("undirectable", "true"); err != nil {
		return false, err
	}
	if err := writer.Close(); err != nil {
		return false, err
	}

	headers := map[string]string{
		"Content-Type":     writer.FormDataContentType(),
		"Accept":           "application/json",
		"X-Requested-With": "XMLHttpRequest",
		"X-Xsrftoken":      token,
		"X-Hhtmfrom":       "negotiation_list",
		"X-Hhtmsource":     "resume_list",
		"Referer":          r.ResolveURL("/applicant/my_resumes"),
	}

	req, err := r.buildRequest(http.MethodPost, "/applicant/resumes/touch", &body, headers)
	if err != nil {
		return false, err
	}

	resp, err := r.requester.Do(req)
	if err != nil {
		return false, err
	}

	return resp.Status == http.StatusOK, nil
}

type MemoryPersistentJar struct {
	mu          sync.Mutex
	cookies     map[string][]*http.Cookie
	persistPath string
}

func cookieEqual(a, b *http.Cookie) bool {
	return a.Name == b.Name &&
		a.Value == b.Value &&
		a.Path == b.Path &&
		a.Domain == b.Domain &&
		a.Secure == b.Secure &&
		a.Expires.Equal(b.Expires)
}

// isValidCookieValue reports whether value contains only bytes that net/http can
// put into a Cookie header. hh.ru stores raw JSON (with double quotes) in its
// client-side "filters*" cookie; net/http silently drops such bytes and logs a
// noisy `invalid byte '"' in Cookie.Value` warning, so we must not send them.
func isValidCookieValue(value string) bool {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b < 0x20 || b >= 0x7f || b == '"' || b == ';' || b == '\\' {
			return false
		}
	}
	return true
}

func NewMemoryPersistentJar(cookiesPath string) (*MemoryPersistentJar, error) {
	jar := &MemoryPersistentJar{
		cookies:     make(map[string][]*http.Cookie),
		persistPath: cookiesPath,
	}

	data, err := os.ReadFile(cookiesPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return jar, nil
		}
		return nil, err
	}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.Split(line, "\t")
		if len(parts) < 7 {
			parts = strings.Fields(line)
		}
		if len(parts) < 7 {
			continue
		}

		domain := parts[0]
		expiresUnix, _ := strconv.ParseInt(parts[4], 10, 64)

		cookie := &http.Cookie{
			Domain: domain,
			Path:   parts[2],
			Secure: strings.EqualFold(parts[3], "TRUE"),
			Name:   parts[5],
			Value:  parts[6],
		}

		if expiresUnix > 0 {
			cookie.Expires = time.Unix(expiresUnix, 0)
		}

		jar.cookies[domain] = append(jar.cookies[domain], cookie)
	}

	if logger != nil {
		for domain, list := range jar.cookies {
			var names []string
			for _, c := range list {
				names = append(names, c.Name)
			}
			logger.Debug("jar loaded %d cookie(s) domain=%s: [%s]", len(list), domain, strings.Join(names, ","))
		}
	}

	return jar, scanner.Err()
}

func (j *MemoryPersistentJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()

	host := u.Hostname()
	changed := false

	for _, cookie := range cookies {
		domain := cookie.Domain
		if domain == "" {
			domain = host
		}

		var updated []*http.Cookie
		exists := false

		for _, c := range j.cookies[domain] {
			if c.Name == cookie.Name && c.Path == cookie.Path {
				exists = true

				if cookie.Expires.IsZero() && !c.Expires.IsZero() {
					cookie.Expires = c.Expires
				}

				if cookieEqual(c, cookie) {
					updated = append(updated, c)
				} else {
					updated = append(updated, cookie)
					changed = true
				}
			} else {
				updated = append(updated, c)
			}
		}

		if !exists {
			updated = append(updated, cookie)
			changed = true
		}

		j.cookies[domain] = updated
	}

	if changed && j.persistPath != "" {
		_ = j.saveLockedTo(j.persistPath)
	}
}

func (j *MemoryPersistentJar) Cookies(u *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()

	var matched []*http.Cookie
	host := u.Hostname()
	now := time.Now()
	changed := false

	for domain, list := range j.cookies {
		// Standard cookie domain semantics: a dot-prefixed domain like ".hh.ru"
		// matches the bare host "hh.ru" and any subdomain "*.hh.ru".
		domainNoDot := strings.TrimPrefix(domain, ".")
		if domain == host ||
			host == domainNoDot ||
			strings.HasSuffix(host, "."+domainNoDot) {

			var active []*http.Cookie

			for _, cookie := range list {
				if !cookie.Expires.IsZero() && cookie.Expires.Before(now) {
					changed = true
					continue
				}

				if cookie.Secure && u.Scheme != "https" {
					continue
				}

				// Keep the cookie persisted, but do not hand it to net/http when
				// it would drop bytes and emit the invalid byte warning.
				if !isValidCookieValue(cookie.Value) {
					active = append(active, cookie)
					continue
				}

				copied := *cookie
				matched = append(matched, &copied)
				active = append(active, cookie)
			}

			if len(active) != len(list) {
				j.cookies[domain] = active
			}
		}
	}

	if changed && j.persistPath != "" {
		_ = j.saveLockedTo(j.persistPath)
	}

	return matched
}

func (j *MemoryPersistentJar) Save(path string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.saveLockedTo(path)
}

func (j *MemoryPersistentJar) saveLockedTo(path string) error {
	if path == "" {
		return nil
	}

	var buffer bytes.Buffer

	buffer.WriteString("# Netscape HTTP Cookie File\n")
	buffer.WriteString("# http://curl.haxx.se/rfc/cookie_spec.html\n")
	buffer.WriteString("# This is a generated file! Do not edit.\n\n")

	for domain, list := range j.cookies {
		for _, cookie := range list {
			if cookie.Name == "" {
				continue
			}

			expires := int64(0)
			if !cookie.Expires.IsZero() {
				expires = cookie.Expires.Unix()
			}

			secure := "FALSE"
			if cookie.Secure {
				secure = "TRUE"
			}

			cookiePath := cookie.Path
			if cookiePath == "" {
				cookiePath = "/"
			}

			row := []string{
				domain,
				"TRUE",
				cookiePath,
				secure,
				strconv.FormatInt(expires, 10),
				cookie.Name,
				cookie.Value,
			}

			buffer.WriteString(strings.Join(row, "\t"))
			buffer.WriteByte('\n')
		}
	}

	tmpPath := path + "~"

	if err := os.WriteFile(tmpPath, buffer.Bytes(), 0o600); err != nil {
		return err
	}

	return os.Rename(tmpPath, path)
}

func decodeEmbeddedJSON[T any](data []byte, marker string, out *T) error {
	after, ok := cutEmbeddedJSON(data, marker)
	if !ok {
		// hh.ru embeds its initial state as HTML-escaped JSON, so every quote
		// shows up as an entity in the raw response. Decode the entities and
		// retry: a marker that contains quotes would otherwise never match.
		after, ok = cutEmbeddedJSON([]byte(html.UnescapeString(string(data))), marker)
	}
	if !ok {
		return fmt.Errorf("marker %q not found in response", marker)
	}

	var raw json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(after))
	if err := decoder.Decode(&raw); err != nil {
		return err
	}

	return json.Unmarshal(raw, out)
}

// cutEmbeddedJSON returns the bytes following marker so the value can be decoded
// as JSON. The marker may carry a leading comma to disambiguate nested keys, but
// the same field can also be the first key of an object, so the comma is optional.
func cutEmbeddedJSON(data []byte, marker string) ([]byte, bool) {
	if _, after, ok := bytes.Cut(data, []byte(marker)); ok {
		return after, true
	}
	if trimmed := strings.TrimPrefix(marker, ","); trimmed != marker {
		if _, after, ok := bytes.Cut(data, []byte(trimmed)); ok {
			return after, true
		}
	}
	return nil, false
}

func parseConfig(args []string) (Config, error) {
	wd, err := os.Getwd()
	if err != nil {
		wd = "."
	}

	cfg := Config{}

	fs := flag.NewFlagSet("hh-ai-responder", flag.ExitOnError)

	fs.StringVar(&cfg.SearchURL, "u", "", "URL для поиска вакансий")
	fs.StringVar(&cfg.CookiesPath, "c", filepath.Join(wd, "cookies.txt"), "Путь к файлу cookies")
	fs.StringVar(&cfg.LogLevel, "l", "info", "Уровень логирования: debug, info, warn, error")
	fs.StringVar(&cfg.Resume, "r", "", "ID резюме (если не указан — используется последнее)")
	fs.StringVar(&cfg.OutputPath, "o", "", "Файл для вывода результатов (по умолчанию — в STDOUT)")
	fs.IntVar(&cfg.MaxResponses, "mr", 0, "Пропускать вакансии с количеством откликов больше N")
	fs.BoolVar(&cfg.ListResumes, "R", false, "Показать список резюме и выйти")
	fs.BoolVar(&cfg.ForceLetter, "force-letter", false, "Всегда генерировать сопроводительное письмо")
	fs.DurationVar(&cfg.AITimeout, "ai-timeout", defaultAITimeout, "Общий таймаут AI-запроса: соединение и чтение ответа")
	fs.DurationVar(&cfg.AIConnectTimeout, "ai-connect-timeout", defaultAIConnectTimeout, "Таймаут соединения с AI-сервером")
	fs.DurationVar(&cfg.RequestInterval, "request-interval", defaultRequestInterval, "Минимальный интервал между запросами к hh.ru")
	fs.DurationVar(&cfg.ChatInterval, "chat-interval", defaultChatInterval, "Интервал опроса новых сообщений в чатах (по умолчанию 1m)")
	fs.IntVar(&cfg.MaxChatPages, "maxChatPages", defaultMaxChatPages, "Максимальное число страниц чатов, просматриваемых за один цикл (20 чатов на страницу)")
	fs.DurationVar(&cfg.ChatAgeLimit, "ageLimit", defaultChatAgeLimit, "Не отвечать на чаты, последнее сообщение в которых старше этого возраста")
	fs.IntVar(&cfg.AIAttempts, "ai-attempts", defaultAIAttempts, "Количество попыток отправить запрос к ИИ")
	fs.StringVar(&cfg.AIAPIKey, "ai-api-key", "", "API-ключ AI")
	fs.StringVar(&cfg.AIBaseURL, "ai-base-url", defaultAIBaseURL, "Базовый URL ИИ")
	fs.StringVar(&cfg.AIModel, "ai-model", defaultAIModel, "Название модели")
	fs.StringVar(&cfg.Contacts, "contacts", "", "Контакты для передачи работодателю")
	fs.StringVar(&cfg.GithubURL, "github-url", defaultGithubURL, "Ссылка на GitHub, подставляемая в промпты (chat_user.md, solution.md)")
	fs.StringVar(&cfg.ExtraTestSolutionPrompt, "solution-prompt", "", "Дополнительный промпт для решения тестов при отклике")
	fs.StringVar(&cfg.ExtraChatReplyPrompt, "chat-reply-prompt", "", "Дополнительный промпт для сообщений в чатах с работодателями")
	fs.StringVar(&cfg.ExtraLetterPrompt, "letter-prompt", "", "Дополнительный промпт для сопроводительного письма")
	fs.StringVar(&cfg.PromptsDir, "prompts-dir", defaultPromptsDir, "Каталог с *.md файлами контекста и промптов (chat.md, letter.md, solution.md)")
	fs.Parse(args)

	_ = loadDotEnv(".env")

	flags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		flags[f.Name] = true
	})

	if !flags["u"] {
		cfg.SearchURL = getEnv("HH_SEARCH_URL", cfg.SearchURL)
	}
	if !flags["r"] {
		cfg.Resume = getEnv("HH_RESUME", cfg.Resume)
	}
	if !flags["ai-base-url"] {
		cfg.AIBaseURL = getEnv("HH_AI_BASE_URL", cfg.AIBaseURL)
	}
	if !flags["ai-model"] {
		cfg.AIModel = getEnv("HH_AI_MODEL", cfg.AIModel)
	}
	if !flags["ai-api-key"] {
		cfg.AIAPIKey = getEnv("HH_AI_API_KEY", cfg.AIAPIKey)
	}
	if !flags["letter-prompt"] {
		cfg.ExtraLetterPrompt = getEnv("HH_LETTER_PROMPT", cfg.ExtraLetterPrompt)
	}
	if !flags["solution-prompt"] {
		cfg.ExtraTestSolutionPrompt = getEnv("HH_SOLUTION_PROMPT", cfg.ExtraTestSolutionPrompt)
	}
	if !flags["chat-reply-prompt"] {
		cfg.ExtraChatReplyPrompt = getEnv("HH_CHAT_REPLY_PROMPT", cfg.ExtraChatReplyPrompt)
	}
	if !flags["contacts"] {
		cfg.Contacts = getEnv("HH_CONTACTS", cfg.Contacts)
	}
	if !flags["github-url"] {
		cfg.GithubURL = getEnv("HH_GITHUB_URL", cfg.GithubURL)
	}
	if !flags["prompts-dir"] {
		cfg.PromptsDir = getEnv("HH_PROMPTS_DIR", cfg.PromptsDir)
	}
	if !flags["chat-interval"] {
		if value := getEnv("HH_CHAT_INTERVAL", ""); value != "" {
			interval, err := time.ParseDuration(value)
			if err != nil {
				return Config{}, fmt.Errorf("invalid HH_CHAT_INTERVAL: %w", err)
			}
			cfg.ChatInterval = interval
		}
	}
	if !flags["maxChatPages"] {
		if value := getEnv("HH_MAX_CHAT_PAGES", ""); value != "" {
			pages, err := strconv.Atoi(value)
			if err != nil {
				return Config{}, fmt.Errorf("invalid HH_MAX_CHAT_PAGES: %w", err)
			}
			cfg.MaxChatPages = pages
		}
	}
	if !flags["ageLimit"] {
		if value := getEnv("HH_CHAT_AGE_LIMIT", ""); value != "" {
			limit, err := time.ParseDuration(value)
			if err != nil {
				return Config{}, fmt.Errorf("invalid HH_CHAT_AGE_LIMIT: %w", err)
			}
			cfg.ChatAgeLimit = limit
		}
	}

	if cfg.AIAttempts < 1 {
		return Config{}, errors.New("ai-attempts must be greater than 0")
	}
	if cfg.AITimeout <= 0 {
		return Config{}, errors.New("ai-timeout must be greater than 0")
	}
	if cfg.AIConnectTimeout <= 0 {
		return Config{}, errors.New("ai-connect-timeout must be greater than 0")
	}
	if cfg.AIConnectTimeout > cfg.AITimeout {
		return Config{}, errors.New("ai-connect-timeout must not exceed ai-timeout")
	}
	if cfg.RequestInterval <= 0 {
		return Config{}, errors.New("request-interval must be greater than 0")
	}
	if cfg.ChatInterval <= 0 {
		return Config{}, errors.New("chat-interval must be greater than 0")
	}
	if cfg.MaxChatPages < 1 {
		return Config{}, errors.New("maxChatPages must be greater than 0")
	}
	if cfg.ChatAgeLimit <= 0 {
		return Config{}, errors.New("ageLimit must be greater than 0")
	}

	return cfg, nil
}

func getEnv(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func loadDotEnv(path string) error {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(line[len("export "):])
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}

		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)

		if key == "" {
			continue
		}

		// Удаляем комментарий только вне кавычек.
		if len(value) > 0 && value[0] != '"' && value[0] != '\'' {
			if idx := strings.Index(value, " #"); idx >= 0 {
				value = strings.TrimSpace(value[:idx])
			}
		}

		if len(value) >= 2 {
			switch value[0] {
			case '"':
				if value[len(value)-1] == '"' {
					if unquoted, err := strconv.Unquote(value); err == nil {
						value = unquoted
					}
				}

			case '\'':
				if value[len(value)-1] == '\'' {
					// strconv.Unquote не умеет одинарные кавычки для строк.
					value = value[1 : len(value)-1]
				}
			}
		}

		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}

	return scanner.Err()
}

func parseLogLevel(level string) LogLevel {
	switch strings.ToLower(level) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

func (r *HHAIResponder) Run() {
	logger.Info("Starting tasks...")

	// Всё, что связано с активным поиском вакансий (поднятие резюме, статус
	// "в поиске", отклики), запускается только когда задан поиск (-u /
	// HH_SEARCH_URL). Без него приложение отвечает только в чатах.
	if r.searchEnabled {
		// Touch resume loop (every 4h after completion)
		go func() {
			for {
				select {
				case <-r.ctx.Done():
					return
				default:
				}

				updated, err := r.TouchResume()
				if err != nil {
					logger.Error("Touch resume error: %v", err)
				} else if updated {
					logger.Info("Resume updated")
				} else {
					logger.Warn("Resume not updated (hh.ru declined the touch, usually because it was touched recently)")
				}

				select {
				case <-r.ctx.Done():
					return
				case <-time.After(4 * time.Hour):
				}
			}
		}()

		go func() {
			for {
				select {
				case <-r.ctx.Done():
					return
				default:
				}

				success, _ := r.SetActiveJobSearchStatus()
				if success {
					logger.Info("Job search status is active")
				} else {
					logger.Warn("Can't change job search status")
				}

				select {
				case <-r.ctx.Done():
					return
				case <-time.After(24 * time.Hour):
				}
			}
		}()

		// Apply vacancies loop (every 12h after completion)
		go func() {
			for {
				select {
				case <-r.ctx.Done():
					return
				default:
				}

				if err := r.ApplyVacancies(); err != nil {
					logger.Error("Apply error: %v", err)
				}

				select {
				case <-r.ctx.Done():
					return
				case <-time.After(12 * time.Hour):
				}
			}
		}()
	} else {
		logger.Info("No search URL provided: running in chat-only mode, vacancy search and applications are disabled")
	}

	// Auto chat loop: непрерывно пересканирует чаты на новые сообщения
	// работодателя (включая автоответы на наши собственные сообщения) и
	// отвечает на них, пока приложение не будет остановлено пользователем.
	go func() {
		for {
			select {
			case <-r.ctx.Done():
				return
			default:
			}

			if err := r.AutoRespondChats(); err != nil {
				logger.Error("Auto chat error: %v", err)
			}

			select {
			case <-r.ctx.Done():
				return
			case <-time.After(r.chatInterval):
			}
		}
	}()

	// Block main until shutdown
	<-r.ctx.Done()
	logger.Info("Shutting down...")
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := parseConfig(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	logger = NewLogger(os.Stderr, parseLogLevel(cfg.LogLevel))

	responder, err := NewHHAIResponder(ctx, cfg)
	if err != nil {
		logger.Error("%v", err)
		os.Exit(1)
	}

	if cfg.ListResumes {
		for _, res := range responder.resumes {
			fmt.Printf("%s\t%s\n", res.Hash, res.Title)
		}
		return
	}

	responder.Run()
}

func cloneValues(values url.Values) url.Values {
	result := make(url.Values, len(values))
	for key, list := range values {
		result[key] = append([]string(nil), list...)
	}
	return result
}

func unexpectedHTTPStatus(status int) error {
	return fmt.Errorf("unexpected HTTP status %d %s", status, http.StatusText(status))
}

func parseJSON[T any](answer string, target *T) error {
	start := strings.Index(answer, "{")
	end := strings.LastIndex(answer, "}")

	if start == -1 || end == -1 || end < start {
		return errors.New("ai returned invalid JSON")
	}

	raw := answer[start : end+1]

	if err := json.Unmarshal([]byte(raw), target); err != nil {
		return fmt.Errorf("json unmarshal failed: %w; json=%s", err, raw)
	}

	return nil
}
