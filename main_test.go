package main

import (
	"encoding/json"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecodeEmbeddedJSONRaw(t *testing.T) {
	body := []byte(`<html><script>window.__STATE__={"query":"go","vacancies":[{"vacancyId":1,"name":"Go Dev"}]}</script></html>`)

	var vacancies []Vacancy
	if err := decodeEmbeddedJSON(body, `,"vacancies":`, &vacancies); err != nil {
		t.Fatalf("raw decode failed: %v", err)
	}
	if len(vacancies) != 1 || vacancies[0].ID != 1 || vacancies[0].Name != "Go Dev" {
		t.Fatalf("unexpected vacancies: %+v", vacancies)
	}
}

func TestDecodeEmbeddedJSONHTMLEscaped(t *testing.T) {
	// hh.ru wraps its initial state in HTML, so quotes end up escaped as
	// entities and a marker that contains quotes never matches the raw body.
	raw := `<html><template>{"query":"go","vacancies":[{"vacancyId":2,"name":"Escaped"}]}</template></html>`
	escaped := html.EscapeString(raw)
	if escaped == raw {
		t.Fatal("expected html.EscapeString to change the body")
	}

	var vacancies []Vacancy
	if err := decodeEmbeddedJSON([]byte(escaped), `,"vacancies":`, &vacancies); err != nil {
		t.Fatalf("escaped decode failed: %v", err)
	}
	if len(vacancies) != 1 || vacancies[0].ID != 2 || vacancies[0].Name != "Escaped" {
		t.Fatalf("unexpected vacancies: %+v", vacancies)
	}
}

func TestDecodeEmbeddedJSONFirstKey(t *testing.T) {
	// The field can also be the first key of an object, so the leading comma in
	// the marker is optional.
	body := []byte(`<script>window.__STATE__={"vacancies":[{"vacancyId":3}]}</script>`)

	var vacancies []Vacancy
	if err := decodeEmbeddedJSON(body, `,"vacancies":`, &vacancies); err != nil {
		t.Fatalf("first-key decode failed: %v", err)
	}
	if len(vacancies) != 1 || vacancies[0].ID != 3 {
		t.Fatalf("unexpected vacancies: %+v", vacancies)
	}
}

func TestIsValidCookieValue(t *testing.T) {
	valid := []string{"abc", "a-b_c.d", "9_6r1fVOVOIpVBd1rTyYiqd8xk0w", "Europe%2FMoscow", "a+b/c="}
	for _, v := range valid {
		if !isValidCookieValue(v) {
			t.Errorf("expected %q to be a valid cookie value", v)
		}
	}

	invalid := []string{`{"showFilters":false}`, "a;b", `a\b`, "a\nb", "caf\u00e9"}
	for _, v := range invalid {
		if isValidCookieValue(v) {
			t.Errorf("expected %q to be an invalid cookie value", v)
		}
	}
}

func TestJarDoesNotSendInvalidCookieValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cookies.txt")
	content := "# Netscape HTTP Cookie File\n" +
		"hh.ru\tTRUE\t/\tFALSE\t0\t_xsrf\tabc123\n" +
		"hh.ru\tTRUE\t/\tFALSE\t0\tfilters1\t{\"showFilters\":false}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	jar, err := NewMemoryPersistentJar(path)
	if err != nil {
		t.Fatal(err)
	}

	u, err := url.Parse("https://hh.ru")
	if err != nil {
		t.Fatal(err)
	}

	sent := make(map[string]bool)
	for _, c := range jar.Cookies(u) {
		sent[c.Name] = true
	}

	if !sent["_xsrf"] {
		t.Fatalf("expected _xsrf to be sent, got %v", sent)
	}
	if sent["filters1"] {
		t.Fatalf("cookie with invalid value must not be sent, got %v", sent)
	}

	// The invalid cookie is still persisted for later use.
	reloaded, err := NewMemoryPersistentJar(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted := false
	for _, list := range reloaded.cookies {
		for _, c := range list {
			if c.Name == "filters1" {
				persisted = true
			}
		}
	}
	if !persisted {
		t.Fatal("invalid cookie should remain persisted in the jar")
	}
}

func TestIsVacancySearchConfigured(t *testing.T) {
	cases := []struct {
		name      string
		searchURL string
		want      bool
	}{
		{"empty", "", false},
		{"spaces", "   ", false},
		{"whitespace only", "\t\n ", false},
		{"url", "https://hh.ru/search/vacancy?text=go", true},
		{"trimmed url", "  https://hh.ru/search/vacancy  ", true},
	}

	for _, tc := range cases {
		if got := isVacancySearchConfigured(tc.searchURL); got != tc.want {
			t.Errorf("%s: isVacancySearchConfigured(%q) = %v, want %v",
				tc.name, tc.searchURL, got, tc.want)
		}
	}
}

func TestResumeSearchParamsChatOnlyMode(t *testing.T) {
	// Without a search URL the app must not fabricate search params from the
	// selected resume, otherwise it silently starts searching and applying.
	params := resumeSearchParams(false, nil, "resume-hash")
	if len(params) != 0 {
		t.Fatalf("expected no search params in chat-only mode, got %v", params)
	}
}

func TestResumeSearchParamsAddsResumeWhenEmpty(t *testing.T) {
	params := resumeSearchParams(true, nil, "resume-hash")
	if got := params.Get("resume"); got != "resume-hash" {
		t.Fatalf("expected resume=resume-hash, got %q", got)
	}
}

func TestResumeSearchParamsKeepsExplicitFilters(t *testing.T) {
	// An explicit search URL already carries its own query string, so the
	// resume fallback must not overwrite it.
	explicit := url.Values{}
	explicit.Set("text", "go")
	explicit.Set("resume", "explicit-hash")

	params := resumeSearchParams(true, explicit, "resume-hash")
	if got := params.Get("text"); got != "go" {
		t.Fatalf("expected text=go to be preserved, got %q", got)
	}
	if got := params.Get("resume"); got != "explicit-hash" {
		t.Fatalf("expected explicit resume to be preserved, got %q", got)
	}
}

func TestLoadProfileStateMergesResumeProfileBlobs(t *testing.T) {
	// The resume profile page embeds the resume list in the
	// ResumeProfileFront-InitialState template, while the site config (chatik
	// host and friends) is only present in the global {"redirectConfig": state.
	resumeState := `{"userType":"applicant","userId":"42","latestResumeHash":"hash-1",` +
		`"account":{"firstName":"Ivan"},` +
		`"applicantResumes":[{"_attributes":{"id":"7","hash":"hash-1","user":"42"},` +
		`"title":[{"string":"Go dev"}],"salary":[{"amount":100,"currency":"RUR"}],` +
		`"area":[{"title":"Moscow"}],"keySkills":[{"string":"Go"}]}]}`
	pageState := `{"redirectConfig":{"strictMode":true},` +
		`"account":{"firstName":"Ivan","lastName":"Petrov"},` +
		`"config":{"externalMicroFrontendHosts":{"chatik":"https://chatik.hh.ru",` +
		`"resume-profile-front":"https://resume-profile-front.hh.ru"}}}`

	body := `<html><noindex><template class="ResumeProfileFront-InitialState">` +
		resumeState + `</template></noindex><script>` + pageState + `</script></html>`

	state, err := loadProfileState(unescapeEmbeddedJSON(body))
	if err != nil {
		t.Fatalf("loadProfileState: %v", err)
	}

	if state.LatestResumeHash != "hash-1" {
		t.Fatalf("expected latestResumeHash=hash-1, got %q", state.LatestResumeHash)
	}
	if state.UserId != "42" {
		t.Fatalf("expected userId=42, got %q", state.UserId)
	}
	if len(state.ApplicantResumes) != 1 {
		t.Fatalf("expected 1 resume, got %d", len(state.ApplicantResumes))
	}
	if got := state.ApplicantResumes[0].Attributes.Hash; got != "hash-1" {
		t.Fatalf("expected resume hash-1, got %q", got)
	}
	if got := state.Account.LastName; got != "Petrov" {
		t.Fatalf("expected lastName merged from the page state, got %q", got)
	}
	if got := state.Config.ExternalMicroFrontendHosts.Chatik; got != "https://chatik.hh.ru" {
		t.Fatalf("expected chatik host from the page state, got %q", got)
	}
	if got := state.Config.ExternalMicroFrontendHosts.ResumeProfileFront; got != "https://resume-profile-front.hh.ru" {
		t.Fatalf("expected resume profile host from the page state, got %q", got)
	}
}

func TestUnescapeEmbeddedJSON(t *testing.T) {
	raw := `{"latestResumeHash":"hash-1","applicantResumes":[]}`

	escapedVariants := map[string]string{
		"numeric": "&#34;",
		"named":   "\x26quot;",
	}
	for name, entity := range escapedVariants {
		escaped := strings.ReplaceAll(raw, `"`, entity)
		if got := unescapeEmbeddedJSON(escaped); got != raw {
			t.Fatalf("%s entities: expected %q, got %q", name, raw, got)
		}
	}

	if got := unescapeEmbeddedJSON(raw); got != raw {
		t.Fatalf("plain JSON must be returned unchanged, got %q", got)
	}
}

func TestLogosUnmarshalAcceptsObjectArrayAndSingleItem(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{
			name: "wrapper object",
			raw:  `{"logo":[{"@type":"logo","@url":"https://img/1"},{"@type":"logo","@url":"https://img/2"}]}`,
			want: []string{"https://img/1", "https://img/2"},
		},
		{
			name: "bare array",
			raw:  `[{"@type":"logo","@url":"https://img/1"}]`,
			want: []string{"https://img/1"},
		},
		{
			name: "single item",
			raw:  `{"@type":"logo","@url":"https://img/1"}`,
			want: []string{"https://img/1"},
		},
		{name: "empty array", raw: `[]`, want: nil},
		{name: "null", raw: `null`, want: nil},
	}

	for _, tc := range cases {
		var logos Logos
		if err := json.Unmarshal([]byte(tc.raw), &logos); err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}

		if len(logos.Logo) != len(tc.want) {
			t.Fatalf("%s: got %d logos, want %d: %+v",
				tc.name, len(logos.Logo), len(tc.want), logos.Logo)
		}
		for i, wantURL := range tc.want {
			if logos.Logo[i].URL != wantURL {
				t.Fatalf("%s: logo %d URL = %q, want %q",
					tc.name, i, logos.Logo[i].URL, wantURL)
			}
		}
	}
}

func TestBadgesUnmarshalAcceptsBareArray(t *testing.T) {
	var badges Badges
	if err := json.Unmarshal([]byte(`[{"type":"verified","description":"Checked"}]`), &badges); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(badges.Badge) != 1 || badges.Badge[0].Type != "verified" {
		t.Fatalf("unexpected badges: %+v", badges.Badge)
	}
}

// chat_data used to be decoded into one huge struct, so an unexpected shape of
// a nested resource (e.g. "company.logos" arriving as an array) aborted
// decoding of the whole chat and messages were never loaded.
func TestChatDataUnmarshalAcceptsArrayLogos(t *testing.T) {
	body := []byte(`{
		"chat": {
			"id": 5778331345,
			"messages": {"items": [{"id": 1, "text": "Здравствуйте!"}]}
		},
		"resources": {
			"vacancies": {
				"12345": {
					"vacancyId": 12345,
					"name": "Go Developer",
					"company": {
						"id": 1,
						"name": "Acme",
						"logos": [{"@type": "logo", "@url": "https://img/logo"}]
					}
				}
			}
		}
	}`)

	var resp ChatDataResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("chat_data with array logos must decode: %v", err)
	}

	logos := resp.Resources.Vacancies["12345"].Company.Logos.Logo
	if len(logos) != 1 || logos[0].URL != "https://img/logo" {
		t.Fatalf("unexpected logos: %+v", logos)
	}
}

// hh.ru used to send vacancy "professionalRoleIds" wrapped into objects, but the
// current payload is a plain array of numbers. Decoding the numbers into the
// wrapper struct failed with "cannot unmarshal number into Go struct field
// ChatDetailVacancy.resources.vacancies.professionalRoleIds of type
// main.ProfessionalRole" and dropped all resources.
func TestProfessionalRoleIDsUnmarshal(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []int
	}{
		{name: "numbers", raw: `[11,12]`, want: []int{11, 12}},
		{name: "single number", raw: `[11]`, want: []int{11}},
		{name: "wrapped objects", raw: `[{"professionalRoleId":[11,12]}]`, want: []int{11, 12}},
		{name: "null", raw: `null`, want: nil},
		{name: "unexpected shape", raw: `"oops"`, want: nil},
	}

	for _, tc := range tests {
		var ids ProfessionalRoleIDs
		if err := json.Unmarshal([]byte(tc.raw), &ids); err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if len(ids) != len(tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, ids, tc.want)
		}
		for i := range tc.want {
			if ids[i] != tc.want[i] {
				t.Fatalf("%s: got %v, want %v", tc.name, ids, tc.want)
			}
		}
	}
}

// "employment" is a plain string in the real payload (it used to be an object),
// which used to abort decoding of the whole resources block with
// "cannot unmarshal string into Go struct field ChatDetailVacancy...employment
// of type main.Employment".
func TestEmploymentUnmarshalAcceptsStringAndObject(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "string", raw: `"FULL"`, want: "FULL"},
		{name: "object", raw: `{"@type":"PART"}`, want: "PART"},
		{name: "null", raw: `null`, want: ""},
		{name: "unexpected shape", raw: `42`, want: ""},
	}

	for _, tc := range tests {
		var employment Employment
		if err := json.Unmarshal([]byte(tc.raw), &employment); err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if employment.Type != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, employment.Type, tc.want)
		}
	}
}

func TestChatDataUnmarshalAcceptsStringEmployment(t *testing.T) {
	body := []byte(`{
		"chat": {"id": 5778331345},
		"resources": {
			"vacancies": {
				"12345": {
					"vacancyId": 12345,
					"name": "Go Developer",
					"employment": "FULL",
					"company": {"name": "Acme"},
					"compensation": {"from": 100000, "to": 150000, "currencyCode": "RUR"}
				}
			}
		}
	}`)

	var resp ChatDataResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("string employment must decode: %v", err)
	}

	vacancy := resp.Resources.Vacancies["12345"]
	if vacancy.Employment.Type != "FULL" {
		t.Fatalf("unexpected employment: %+v", vacancy.Employment)
	}
	if vacancy.Name != "Go Developer" || vacancy.Company.Name != "Acme" {
		t.Fatalf("vacancy data lost: %+v", vacancy)
	}
	if vacancy.Compensation.From == nil || *vacancy.Compensation.From != 100000 {
		t.Fatalf("compensation lost: %+v", vacancy.Compensation)
	}
}

// hh.ru sends workFormats, workScheduleByDays, workingHours and
// experimentalModes as arrays of plain strings, not as arrays of wrapper
// objects, which used to skip those fields in every vacancy.
func TestChatDataVacancyUnmarshalAcceptsStringEnumLists(t *testing.T) {
	body := []byte(`{
		"chat": {"id": 5778331345},
		"resources": {
			"vacancies": {
				"12345": {
					"vacancyId": 12345,
					"name": "Go Developer",
					"workFormats": ["REMOTE", "HYBRID"],
					"workScheduleByDays": ["FIVE_DAYS"],
					"workingHours": ["FULL_DAY"],
					"experimentalModes": ["ACCEPT_LABOR_CONTRACT"]
				}
			}
		}
	}`)

	var resp ChatDataResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("string enum lists must decode: %v", err)
	}

	vacancy := resp.Resources.Vacancies["12345"]
	if len(vacancy.WorkFormats) != 2 || vacancy.WorkFormats[0] != "REMOTE" || vacancy.WorkFormats[1] != "HYBRID" {
		t.Fatalf("unexpected workFormats: %+v", vacancy.WorkFormats)
	}
	if len(vacancy.WorkScheduleByDays) != 1 || vacancy.WorkScheduleByDays[0] != "FIVE_DAYS" {
		t.Fatalf("unexpected workScheduleByDays: %+v", vacancy.WorkScheduleByDays)
	}
	if len(vacancy.WorkingHours) != 1 || vacancy.WorkingHours[0] != "FULL_DAY" {
		t.Fatalf("unexpected workingHours: %+v", vacancy.WorkingHours)
	}
	if len(vacancy.ExperimentalModes) != 1 || vacancy.ExperimentalModes[0] != "ACCEPT_LABOR_CONTRACT" {
		t.Fatalf("unexpected experimentalModes: %+v", vacancy.ExperimentalModes)
	}
}

// A field with a shape the struct does not model must not abort the whole
// resources decode: the vacancy itself (and other vacancies) stay usable.
func TestChatDataVacancySkipsUnexpectedFieldShape(t *testing.T) {
	body := []byte(`{
		"chat": {"id": 5778331345},
		"resources": {
			"vacancies": {
				"12345": {
					"vacancyId": 12345,
					"name": "Go Developer",
					"workFormats": "REMOTE",
					"company": {"name": "Acme"}
				},
				"67890": {"vacancyId": 67890, "name": "Rust Developer"}
			}
		}
	}`)

	var resp ChatDataResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unexpected field shape must not abort decoding: %v", err)
	}

	if got := resp.Resources.Vacancies["12345"]; got.Name != "Go Developer" || got.Company.Name != "Acme" {
		t.Fatalf("vacancy data lost: %+v", got)
	}
	if got := resp.Resources.Vacancies["67890"]; got.Name != "Rust Developer" {
		t.Fatalf("second vacancy data lost: %+v", got)
	}
}

func TestChatDataUnmarshalAcceptsNumericProfessionalRoleIds(t *testing.T) {
	body := []byte(`{
		"chat": {"id": 5778331345},
		"resources": {
			"vacancies": {
				"12345": {
					"vacancyId": 12345,
					"name": "Go Developer",
					"professionalRoleIds": [11, 12]
				}
			}
		}
	}`)

	var resp ChatDataResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("numeric professionalRoleIds must decode: %v", err)
	}

	roles := resp.Resources.Vacancies["12345"].ProfessionalRoleIds
	if len(roles) != 2 || roles[0] != 11 || roles[1] != 12 {
		t.Fatalf("unexpected professional roles: %+v", roles)
	}
}

func TestDecodeChatDataResponseFallsBackOnUnexpectedResources(t *testing.T) {
	// vacancyProperties is an object in the real payload; anything else makes
	// the strict decode fail, but messages must still be available.
	body := []byte(`{
		"chat": {
			"id": 5778331345,
			"messages": {"items": [{"id": 1, "text": "Здравствуйте!"}]}
		},
		"resources": {
			"vacancies": {
				"12345": {
					"vacancyId": 12345,
					"name": "Go Developer",
					"vacancyProperties": "unexpected"
				}
			}
		},
		"chatStates": {"writeMessageState": {"allowed": true}}
	}`)

	resp, err := decodeChatDataResponse(body)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Chat.Messages.Items) != 1 {
		t.Fatalf("expected 1 message, got %d", len(resp.Chat.Messages.Items))
	}
	if resp.Chat.Messages.Items[0].Text != "Здравствуйте!" {
		t.Fatalf("unexpected message text: %q", resp.Chat.Messages.Items[0].Text)
	}
	if !resp.ChatStates.WriteMessageState.Allowed {
		t.Fatal("expected writeMessageState to be preserved")
	}
}

func TestDecodeChatDataResponseRejectsBrokenChat(t *testing.T) {
	if _, err := decodeChatDataResponse([]byte(`{"chat":{"id":"not-a-number"}}`)); err == nil {
		t.Fatal("expected an error for a broken chat payload")
	}
}

func TestParseConfigChatScanSettings(t *testing.T) {
	cfg, err := parseConfig([]string{"-maxChatPages", "25", "-ageLimit", "12h30m"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.MaxChatPages != 25 {
		t.Fatalf("MaxChatPages = %d, want 25", cfg.MaxChatPages)
	}
	if want := 12*time.Hour + 30*time.Minute; cfg.ChatAgeLimit != want {
		t.Fatalf("ChatAgeLimit = %s, want %s", cfg.ChatAgeLimit, want)
	}
}

func TestParseConfigChatScanDefaults(t *testing.T) {
	if defaultMaxChatPages != 10 {
		t.Fatalf("defaultMaxChatPages = %d, want 10", defaultMaxChatPages)
	}
	if defaultChatAgeLimit != 72*time.Hour {
		t.Fatalf("defaultChatAgeLimit = %s, want 72h", defaultChatAgeLimit)
	}
}

func TestParseConfigRejectsInvalidChatScanSettings(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "zero pages", args: []string{"-maxChatPages", "0"}},
		{name: "negative pages", args: []string{"-maxChatPages", "-3"}},
		{name: "zero age limit", args: []string{"-ageLimit", "0s"}},
		{name: "negative age limit", args: []string{"-ageLimit", "-1h"}},
	}

	for _, tc := range tests {
		if _, err := parseConfig(tc.args); err == nil {
			t.Fatalf("%s: expected a validation error", tc.name)
		}
	}
}

func TestParseConfigGithubURLDefault(t *testing.T) {
	// Run from an empty directory so that a local .env cannot affect the result.
	t.Chdir(t.TempDir())
	t.Setenv("HH_GITHUB_URL", "")

	cfg, err := parseConfig(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.GithubURL != defaultGithubURL {
		t.Fatalf("GithubURL = %q, want %q", cfg.GithubURL, defaultGithubURL)
	}
}

func TestParseConfigGithubURLFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HH_GITHUB_URL", "https://github.com/from-env")

	const want = "https://github.com/from-flag"
	cfg, err := parseConfig([]string{"-github-url", want})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.GithubURL != want {
		t.Fatalf("GithubURL = %q, want %q (flag must win over env)", cfg.GithubURL, want)
	}
}

func TestParseConfigGithubURLFromEnv(t *testing.T) {
	t.Chdir(t.TempDir())
	const want = "https://github.com/from-env"
	t.Setenv("HH_GITHUB_URL", want)

	cfg, err := parseConfig(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.GithubURL != want {
		t.Fatalf("GithubURL = %q, want %q", cfg.GithubURL, want)
	}
}
