package admin

import "maps"

// campaignPostbacksBody is the JSON Schema of the PUT /api/campaigns/{id}/postbacks request.
var campaignPostbacksBody = map[string]any{
	"type":        "array",
	"description": "Complete list of outbound postback templates of the campaign; it replaces the stored list.",
	"items": map[string]any{
		"type":     "object",
		"required": []any{"url"},
		"properties": map[string]any{
			"id":       map[string]any{"type": "string", "description": "Template id."},
			"name":     map[string]any{"type": "string", "description": "Template label."},
			"url":      map[string]any{"type": "string", "description": "Address to call, may hold macros."},
			"method":   map[string]any{"type": "string", "description": "HTTP method; default GET."},
			"statuses": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Conversion statuses that fire it; empty fires for every status."},
		},
	},
}

// s2sPostbacksBody is the JSON Schema of the PUT /api/s2s request: the template item of
// campaignPostbacksBody with the description of the shared catalog.
var s2sPostbacksBody = catalogSchemaWith(campaignPostbacksBody,
	"Complete list of the shared server-to-server templates of the current section; it replaces the visible ones.")

// campaignListBody is the JSON Schema of the PUT /api/groups request.
var campaignListBody = map[string]any{
	"type":        "array",
	"description": "Complete list of the campaigns of the current section; a campaign left out of the array is removed.",
	"items": map[string]any{
		"type":                 "object",
		"additionalProperties": true,
		"description":          "Campaign record, the same as the body of PUT /api/groups/{id}.",
	},
}

// catalogSchemaWith returns a shallow copy of schema with its description replaced.
// schema is not changed.
func catalogSchemaWith(schema map[string]any, desc string) map[string]any {
	out := maps.Clone(schema)
	out["description"] = desc
	return out
}

var (
	// catalogSavedAnswer is the success body of the routes that store a change.
	catalogSavedAnswer = map[string]string{"status": "saved"}
	// catalogDeletedAnswer is the success body of the routes that remove a record.
	catalogDeletedAnswer = map[string]string{"status": "deleted"}
)

// catalogNote is one sentence added to the text of a route, in the three languages.
type catalogNote struct{ EN, RU, UK string }

// catalogNoun is a noun of a catalog in one language: the singular as the object of a verb,
// the plural as the subject, and the plural after "list of".
type catalogNoun struct{ Acc, Pl, GenPl string }

// catalogDoc describes one catalog collection for catalogRouteDocs.
//
// base is the collection path, for example /api/offers. one is the singular noun and the
// operationId stem, many the plural noun. body lists the key fields of a record for the
// request body; bodyRU and bodyUK say the same in Russian and Ukrainian. ru and uk are the
// nouns of the localized texts. example is a request body and record a stored record as the
// answers show it. create and remove add a sentence to the create and delete texts.
// conflicts marks a catalog whose replace and delete may answer 409.
type catalogDoc struct {
	base, one, many string
	body            string
	bodyRU, bodyUK  string
	ru, uk          catalogNoun
	example, record map[string]any
	create, remove  catalogNote
	conflicts       bool
}

// catalogJoin joins the non-empty parts with single spaces.
func catalogJoin(parts ...string) string {
	out := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out != "" {
			out += " "
		}
		out += p
	}
	return out
}

// catalogRouteDocs returns the five CRUD route docs of one catalog.
// c names the collection. Reads are mcpRead; create, update and delete are mcpWrite.
func catalogRouteDocs(c catalogDoc) map[string]routeDoc {
	body := objectBody(c.body)
	replaceErrors := []int{400, 403, 404, 500, 503}
	deleteErrors := []int{403, 404, 500, 503}
	if c.conflicts {
		replaceErrors = []int{400, 403, 404, 409, 500, 503}
		deleteErrors = []int{403, 404, 409, 500, 503}
	}
	docs := map[string]routeDoc{
		"GET " + c.base: {
			ID: "list_" + c.many, Summary: "List " + c.many + ".", MCP: mcpRead,
			Description: "Returns every " + c.one + " the caller may see.",
			RU: docText{
				Summary:     "Список " + c.ru.GenPl + ".",
				Description: "Возвращает все " + c.ru.Pl + ", доступные вызывающему.",
			},
			UK: docText{
				Summary:     "Список " + c.uk.GenPl + ".",
				Description: "Повертає всі " + c.uk.Pl + ", доступні викликачу.",
			},
			Response: []any{c.record},
			Errors:   []int{500, 503},
		},
		"GET " + c.base + "/{id}": {
			ID: "get_" + c.one, Summary: "Get one " + c.one + ".", MCP: mcpRead,
			Description: "Returns the record with this id; 404 when it does not exist or the caller may not see it.",
			RU: docText{
				Summary:     "Получить " + c.ru.Acc + ".",
				Description: "Возвращает запись с этим id; 404, если её нет или вызывающий не должен её видеть.",
			},
			UK: docText{
				Summary:     "Отримати " + c.uk.Acc + ".",
				Description: "Повертає запис з цим id; 404, якщо його немає або викликач не має його бачити.",
			},
			Response: c.record,
			Errors:   []int{404, 500, 503},
		},
		"POST " + c.base: {
			ID: "create_" + c.one, Summary: "Create a " + c.one + ".", Body: body, MCP: mcpWrite,
			Description: catalogJoin("Adds a new record. An empty id is numbered by the server; a taken id answers 409.", c.body, c.create.EN),
			RU: docText{
				Summary:     "Создать " + c.ru.Acc + ".",
				Description: catalogJoin("Добавляет новую запись. Пустой id сервер нумерует сам, занятый id даёт 409.", c.bodyRU, c.create.RU),
			},
			UK: docText{
				Summary:     "Створити " + c.uk.Acc + ".",
				Description: catalogJoin("Додає новий запис. Порожній id сервер нумерує сам, зайнятий id дає 409.", c.bodyUK, c.create.UK),
			},
			Example:  c.example,
			Status:   201,
			Response: c.record,
			Errors:   []int{400, 403, 409, 500, 503},
		},
		"PUT " + c.base + "/{id}": {
			ID: "update_" + c.one, Summary: "Replace a " + c.one + ".", Body: body, MCP: mcpWrite,
			Description: "The id comes from the path; the body replaces the whole record.",
			RU: docText{
				Summary:     "Заменить " + c.ru.Acc + ".",
				Description: "Id берётся из пути; тело заменяет запись целиком.",
			},
			UK: docText{
				Summary:     "Замінити " + c.uk.Acc + ".",
				Description: "Id береться зі шляху; тіло замінює запис повністю.",
			},
			Example:  c.example,
			Response: c.record,
			Errors:   replaceErrors,
		},
		"DELETE " + c.base + "/{id}": {
			ID: "delete_" + c.one, Summary: "Delete a " + c.one + ".", MCP: mcpWrite,
			Description: catalogJoin("Removes the record with this id.", c.remove.EN),
			RU: docText{
				Summary:     "Удалить " + c.ru.Acc + ".",
				Description: catalogJoin("Удаляет запись с этим id.", c.remove.RU),
			},
			UK: docText{
				Summary:     "Видалити " + c.uk.Acc + ".",
				Description: catalogJoin("Видаляє запис з цим id.", c.remove.UK),
			},
			Response: catalogDeletedAnswer,
			Errors:   deleteErrors,
		},
	}
	if c.base == "/api/offers" {
		get := docs["GET "+c.base]
		get.Query = []queryParam{
			strQ("hide_off", "1 leaves out offers whose status is off. Any other value, and a missing parameter, returns them.").
				loc("1 не возвращает офферы с выключенным status. Любое другое значение и отсутствие параметра возвращают их.",
					"1 не повертає офери з вимкненим status. Будь-яке інше значення і відсутність параметра повертають їх."),
		}
		const (
			payEN = " When profit is hidden, payout, payout_currency, payout_model, payout_param and cpl_auto_sale are omitted."
			payRU = " При скрытом profit не отдаются payout, payout_currency, payout_model, payout_param и cpl_auto_sale."
			payUK = " За прихованого profit не віддаються payout, payout_currency, payout_model, payout_param і cpl_auto_sale."
		)
		get.Description += payEN
		get.RU.Description += payRU
		get.UK.Description += payUK
		docs["GET "+c.base] = get
		one := docs["GET "+c.base+"/{id}"]
		one.Description += payEN
		one.RU.Description += payRU
		one.UK.Description += payUK
		docs["GET "+c.base+"/{id}"] = one
		put := docs["PUT "+c.base+"/{id}"]
		put.Description += " When profit is hidden, a save keeps the stored payout, payout_currency, payout_model, payout_param and cpl_auto_sale, and the answer omits them."
		put.RU.Description += " При скрытом profit сохранение оставляет записанные payout, payout_currency, payout_model, payout_param и cpl_auto_sale, а ответ их не содержит."
		put.UK.Description += " За прихованого profit збереження лишає записані payout, payout_currency, payout_model, payout_param і cpl_auto_sale, а відповідь їх не містить."
		docs["PUT "+c.base+"/{id}"] = put
	}
	return docs
}

// catalogDocs lists the catalogs an agent may read and change.
var catalogDocs = []catalogDoc{
	{
		base: "/api/offers", one: "offer", many: "offers",
		body: "Offer record. Key fields: id, name, url, status (boolean), network_id, group, " +
			"countries (lowercase ISO codes), payout_model (cpa, cpc or cpl; empty means cpa; a lead of a cpl offer is counted as a sale), payout, payout_currency, payout_param (boolean; when profit is hidden the answer omits payout, payout_currency, payout_model, payout_param and cpl_auto_sale, a save keeps the stored values and a new offer stores them empty), cpl_auto_sale (boolean; only with cpl; a lead with a non-zero amount also stores a sale written by the tracker, the amount is counted once on that sale, its original status is lead and auto_sale is 1; cleared when the model is not cpl), " +
			"values (list of {name, value}: the engine puts the encoded value in place of {offer_value:name} in url), notes (text), " +
			"upsell (boolean: a later sale of the same click with a new tid is another sale), conv_cap (boolean), conv_cap_limit (number N: with conv_cap on, the offer leaves the rotation until midnight in cap_tz once it has N leads and sales (a sale written by the tracker from the offer is not a unit, and a later sale of that click does not add another); an empty cap_tz is the UTC day; the number stays when the switch is off) and conv_cap_offer_id (kept so a save does not drop an old value; the engine uses fallback_id), conv_total (boolean), conv_total_limit (number N: with conv_total on, the offer leaves the rotation once it has N leads and sales over all time (a sale written by the tracker from the offer is not a unit, and a later sale of that click does not add another); a rejected conversion is not counted; the number stays when the switch is off) and conv_total_offer_id (kept the same way), cap_tz (IANA time zone of the daily limit; empty means the UTC day) and fallback_id (one alternative: a stopped offer and an offer whose limit is used up send the click there and it is counted there; empty means the offer is skipped; a loop ends). action is empty, 404, text, html or none: empty keeps the URL redirect; 404 answers 404; text and html show action_body as text/plain and text/html and are refused when the body is empty; none does not redirect and does not replace the page. An unknown action is refused on save and, if already stored, stays a URL redirect.",
		bodyRU: "Запись оффера. Ключевые поля: id, name, url, status (логическое), network_id, group, " +
			"countries (коды ISO в нижнем регистре), payout_model (cpa, cpc или cpl; пусто — cpa; лид оффера cpl считается продажей), payout, payout_currency, payout_param (логическое; при скрытом profit ответ не содержит payout, payout_currency, payout_model, payout_param и cpl_auto_sale, сохранение оставляет записанные значения, а новый оффер хранит их пустыми), cpl_auto_sale (логическое; только при cpl; лид с ненулевой суммой дополнительно пишет продажу от ядра, сумма входит в доход один раз на этой продаже, её оригинальный статус lead и auto_sale равен 1; при другой модели сбрасывается), " +
			"values (список {name, value}: движок подставляет закодированное значение вместо {offer_value:name} в url), notes (текст), " +
			"upsell (логическое: повторная продажа того же клика с новым tid — ещё одна продажа), conv_cap (логическое), conv_cap_limit (число N: при включённом conv_cap оффер выходит из ротации до полуночи cap_tz, когда набрал N лидов и продаж (продажа, которую ядро дописало из настроек оффера, единицей не считается, и поздняя продажа этого клика вторую не добавляет); пустой cap_tz — сутки UTC; выключенный лимит число хранит) и conv_cap_offer_id (хранится, чтобы сохранение не стёрло старое значение; движок берёт fallback_id), conv_total (логическое), conv_total_limit (число N: при включённом conv_total оффер выходит из ротации, когда набрал N лидов и продаж за всё время (продажа, которую ядро дописало из настроек оффера, единицей не считается, и поздняя продажа этого клика вторую не добавляет); отказ не считается; выключенный лимит число хранит) и conv_total_offer_id (хранится так же), cap_tz (часовой пояс IANA суточного лимита; пусто — сутки UTC) и fallback_id (один альтернативный оффер: остановленный оффер и оффер с исчерпанным лимитом отдают клик туда, и клик считается там; пусто — оффер пропускается; цикл обрывается). action — пусто, 404, text, html или none: пусто оставляет редирект по URL; 404 отвечает 404; text и html отдают action_body как text/plain и text/html и не сохраняются с пустым телом; none не редиректит и не подменяет страницу. Неизвестный action на сохранении отклоняется, а уже записанный на клике остаётся редиректом.",
		bodyUK: "Запис офера. Ключові поля: id, name, url, status (логічне), network_id, group, " +
			"countries (коди ISO в нижньому регістрі), payout_model (cpa, cpc або cpl; порожньо — cpa; лід офера cpl вважається продажем), payout, payout_currency, payout_param (логічне; за прихованого profit відповідь не містить payout, payout_currency, payout_model, payout_param і cpl_auto_sale, збереження лишає записані значення, а новий офер зберігає їх порожніми), cpl_auto_sale (логічне; лише при cpl; лід з ненульовою сумою додатково пише продаж від ядра, сума входить у дохід один раз на цьому продажі, її оригінальний статус lead і auto_sale дорівнює 1; за іншої моделі скидається), " +
			"values (список {name, value}: рушій підставляє закодоване значення замість {offer_value:name} в url), notes (текст), " +
			"upsell (логічне: повторний продаж того самого кліку з новим tid — ще один продаж), conv_cap (логічне), conv_cap_limit (число N: при ввімкненому conv_cap офер виходить із ротації до півночі cap_tz, коли набрав N лідів і продажів (продаж, який ядро дописало з налаштувань офера, одиницею не рахується, і пізніший продаж цього кліка другу не додає); порожній cap_tz — доба UTC; вимкнений ліміт число зберігає) і conv_cap_offer_id (зберігається, щоб збереження не стерло старе значення; рушій бере fallback_id), conv_total (логічне), conv_total_limit (число N: при ввімкненому conv_total офер виходить із ротації, коли набрав N лідів і продажів за весь час (продаж, який ядро дописало з налаштувань офера, одиницею не рахується, і пізніший продаж цього кліка другу не додає); відмова не рахується; вимкнений ліміт число зберігає) і conv_total_offer_id (зберігається так само), cap_tz (часовий пояс IANA добового ліміту; порожньо — доба UTC) і fallback_id (один альтернативний офер: зупинений офер і офер з вичерпаним лімітом віддають клік туди, і клік рахується там; порожньо — офер пропускається; цикл обривається). action — порожньо, 404, text, html або none: порожньо лишає редирект за URL; 404 відповідає 404; text і html віддають action_body як text/plain і text/html і не зберігаються з порожнім тілом; none не редиректить і не підміняє сторінку. Невідомий action при збереженні відхиляється, а вже записаний на кліку лишається редиректом.",
		ru: catalogNoun{"оффер", "офферы", "офферов"},
		uk: catalogNoun{"офер", "офери", "оферів"},
		example: map[string]any{
			"id": "o1", "name": "Spring promo", "url": "https://example.com/offer", "status": true,
			"network_id": "n1", "group": "Spring", "countries": []any{"us", "de"},
			"payout_model": "cpa", "payout": 12.5, "payout_currency": "USD",
			"values": []any{map[string]any{"name": "promo", "value": "spring"}}, "notes": "Weekend traffic only",
			"conv_cap": true, "conv_cap_limit": 100,
		},
		record: map[string]any{
			"id": "o1", "name": "Spring promo", "url": "https://example.com/offer", "status": true,
			"network_id": "n1", "group": "Spring", "countries": []any{"us", "de"},
			"payout_model": "cpa", "payout": 12.5, "payout_currency": "USD",
			"values": []any{map[string]any{"name": "promo", "value": "spring"}}, "notes": "Weekend traffic only",
			"conv_cap": true, "conv_cap_limit": 100,
		},
	},
	{
		base: "/api/landings", one: "landing", many: "landings",
		body: "Landing record. Key fields: id, name, url, status (boolean), " +
			"local (boolean, files served by the engine), entry (file served from the landing directory), group.",
		bodyRU: "Запись лендинга. Ключевые поля: id, name, url, status (логическое), " +
			"local (логическое, файлы отдаёт движок), entry (файл из папки лендинга, который отдаётся), group.",
		bodyUK: "Запис лендінгу. Ключові поля: id, name, url, status (логічне), " +
			"local (логічне, файли віддає рушій), entry (файл із теки лендінгу, який віддається), group.",
		ru: catalogNoun{"лендинг", "лендинги", "лендингов"},
		uk: catalogNoun{"лендінг", "лендінги", "лендінгів"},
		example: map[string]any{
			"id": "l1", "name": "Promo page", "url": "https://example.com/landing", "status": true, "group": "Spring",
		},
		record: map[string]any{
			"id": "l1", "name": "Promo page", "url": "https://example.com/landing", "status": true, "group": "Spring",
		},
		remove: catalogNote{
			EN: "The files of a local landing are removed with it. Needs the landing_files key action.",
			RU: "Файлы локального лендинга удаляются вместе с ним. Нужна галочка ключа landing_files.",
			UK: "Файли локального лендінгу видаляються разом із ним. Потрібна позначка ключа landing_files.",
		},
	},
	{
		base: "/api/affiliate-networks", one: "affiliate_network", many: "affiliate_networks",
		body: "Affiliate network record. Key fields: id, name, " +
			"status (boolean), postback_url (a note for the partner cabinet, the engine does not call it), offer_param, offer_query, group.",
		bodyRU: "Запись партнёрской сети. Ключевые поля: id, name, " +
			"status (логическое), postback_url (заметка для кабинета партнёра, движок его не вызывает), offer_param, offer_query, group.",
		bodyUK: "Запис партнерської мережі. Ключові поля: id, name, " +
			"status (логічне), postback_url (нотатка для кабінету партнера, рушій його не викликає), offer_param, offer_query, group.",
		ru: catalogNoun{"партнёрскую сеть", "партнёрские сети", "партнёрских сетей"},
		uk: catalogNoun{"партнерську мережу", "партнерські мережі", "партнерських мереж"},
		example: map[string]any{
			"id": "n1", "name": "Example Network", "status": true,
			"postback_url": "https://example.com/postback?subid={subid}&status={status}",
			"offer_param":  "offer_id", "offer_query": "sub1={subid}", "group": "CPA",
		},
		record: map[string]any{
			"id": "n1", "name": "Example Network", "status": true,
			"postback_url": "https://example.com/postback?subid={subid}&status={status}",
			"offer_param":  "offer_id", "offer_query": "sub1={subid}", "group": "CPA",
		},
	},
	{
		base: "/api/traffic-sources", one: "traffic_source", many: "traffic_sources",
		body: "Traffic source record. Key fields: id, name, " +
			"parameters (object mapping the query keys the partner sends for keyword and sub_id_1..30), group.",
		bodyRU: "Запись источника трафика. Ключевые поля: id, name, " +
			"parameters (объект: ключи запроса, которые шлёт партнёр, для keyword и sub_id_1..30), group.",
		bodyUK: "Запис джерела трафіку. Ключові поля: id, name, " +
			"parameters (об'єкт: ключі запиту, які надсилає партнер, для keyword і sub_id_1..30), group.",
		ru: catalogNoun{"источник трафика", "источники трафика", "источников трафика"},
		uk: catalogNoun{"джерело трафіку", "джерела трафіку", "джерел трафіку"},
		example: map[string]any{
			"id": "s1", "name": "Example Ads",
			"parameters": map[string]any{"keyword": "kw", "sub_id_1": "campaign_id"}, "group": "Ads",
		},
		record: map[string]any{
			"id": "s1", "name": "Example Ads",
			"parameters": map[string]any{"keyword": "kw", "sub_id_1": "campaign_id"}, "group": "Ads",
		},
	},
	{
		base: "/api/domains", one: "domain", many: "domains",
		body:   "Domain record. Key fields: id, host, group, role, primary (boolean), disabled (boolean).",
		bodyRU: "Запись домена. Ключевые поля: id, host, group, role, primary (логическое), disabled (логическое).",
		bodyUK: "Запис домену. Ключові поля: id, host, group, role, primary (логічне), disabled (логічне).",
		ru:     catalogNoun{"домен", "домены", "доменов"},
		uk:     catalogNoun{"домен", "домени", "доменів"},
		example: map[string]any{
			"id": "d1", "host": "go.example.com", "group": "Main", "role": "links",
		},
		record: map[string]any{
			"id": "d1", "host": "go.example.com", "group": "Main", "role": "links",
			"ok": true, "checked": "2026-11-16T10:30:00Z", "campaigns": 2,
		},
		create: catalogNote{
			EN: "The role is admin, links or both, links by default; only an administrator may set the admin or both role or the primary flag. The check result and the registrar and Cloudflare fields belong to the server. A host that is being bought answers 409.",
			RU: "Роль — admin, links или both, по умолчанию links; роль admin или both и флаг primary может задать только администратор. Результат проверки и поля регистратора и Cloudflare принадлежат серверу. Хост, который сейчас покупается, даёт 409.",
			UK: "Роль — admin, links або both, типово links; роль admin або both і прапорець primary може задати лише адміністратор. Результат перевірки та поля реєстратора й Cloudflare належать серверу. Хост, який зараз купується, дає 409.",
		},
		remove: catalogNote{
			EN: "A domain whose purchase is still pending answers 409.",
			RU: "Домен с неподтверждённой покупкой даёт 409.",
			UK: "Домен із непідтвердженою покупкою дає 409.",
		},
		conflicts: true,
	},
}

// campaignSample is a campaign record as the campaign routes show it.
var campaignSample = map[string]any{
	"id": "promo", "num": 1, "name": "Spring promo", "status": true, "aliases": []any{"spring"},
	"redirect": "stop", "uniq_method": "ip", "uniq_seconds": 86400,
	"custom_url":   map[string]any{"name": "Brief", "url": "https://example.com/brief"},
	"custom_url_2": map[string]any{"name": "Bundle ID", "url": "https://example.com/app"},
	"checker_1":  map[string]any{"name": "Notion", "url": "https://example.com/notion"},
	"checker_2":  map[string]any{"name": "Google Play", "url": "https://play.google.com/store/apps/details?id=com.example.app"},
	"checker_3":  map[string]any{"name": "Example Studio", "url": "https://play.google.com/store/apps/developer?id=example"},
	"checker_4":  map[string]any{"name": "Example campaign", "url": "https://checker.example.com/apps/example"},
	"streams":      []any{map[string]any{"name": "Default", "status": true}},
}

// postbackSample is an outbound postback template as the campaign and S2S routes show it.
var postbackSample = map[string]any{
	"id": "pb-1", "name": "Lead to tracker", "url": "https://example.com/pb?subid={subid}&status={status}",
	"method": "GET", "statuses": []any{"lead", "sale"},
}

// campaignRouteDocs documents campaigns, their postback templates, S2S, spend, landing files,
// the domain check and the boards.
func campaignRouteDocs() map[string]routeDoc {
	docs := map[string]routeDoc{}
	for _, part := range []map[string]routeDoc{campaignCoreDocs(), landingFileDocs(), spendDocs(), boardDocs(), netTemplateDocs()} {
		maps.Copy(docs, part)
	}
	return docs
}

// campaignCoreDocs documents the campaigns, the postback templates of a campaign, the S2S
// catalog and the domain check and notices.
func campaignCoreDocs() map[string]routeDoc {
	return map[string]routeDoc{
		"GET /api/groups": {
			ID: "list_campaigns", Summary: "List campaigns.", MCP: mcpRead,
			Description: "Returns every campaign (group) the caller may see, with its streams. " +
				"Without the flows section every variant, including ?shared=1 and ?summary=1, is a list of reference rows: id, name, status and stream names, with redirect, out, domain_id and source_id empty; a hidden campaign name is empty too. " +
				"Labeled links are custom_url and custom_url_2 through custom_url_10, each {name, url}, omitted when empty. " +
				"checker_1 (Notion), checker_2 (Google Play), checker_3 (the developer console, named after the developer) and checker_4 (the application card in the checker, named after its campaign) are the reserved links of the checker binding, also {name, url}; they take none of the ten slots.",
			RU: docText{
				Summary: "Список кампаний.",
				Description: "Возвращает все кампании (группы), доступные вызывающему, вместе с потоками. " +
					"Без раздела flows любой вариант, включая ?shared=1 и ?summary=1, — справочные строки: id, имя, статус и имена потоков, а redirect, out, domain_id и source_id пустые; скрытое имя кампании тоже пустое. " +
					"Свои ссылки — custom_url и custom_url_2 … custom_url_10, у каждой {name, url}; пустая пара не пишется. " +
					"checker_1 (Notion), checker_2 (Google Play), checker_3 (консоль разработчика, с именем разработчика) и checker_4 (карточка приложения в чекере, с названием его кампании) — зарезервированные ссылки привязки к чекеру, тоже {name, url}; они не занимают ни один из десяти слотов.",
			},
			UK: docText{
				Summary: "Список кампаній.",
				Description: "Повертає всі кампанії (групи), доступні викликачу, разом із потоками. " +
					"Без розділу flows будь-який варіант, включно з ?shared=1 і ?summary=1, — довідкові рядки: id, ім'я, статус і імена потоків, а redirect, out, domain_id і source_id порожні; приховане ім'я кампанії теж порожнє. " +
					"Власні посилання — custom_url і custom_url_2 … custom_url_10, у кожного {name, url}; порожня пара не пишеться. " +
					"checker_1 (Notion), checker_2 (Google Play), checker_3 (консоль розробника, з іменем розробника) і checker_4 (картка застосунку в чекері, з назвою його кампанії) — зарезервовані посилання прив'язки до чекера, теж {name, url}; вони не займають жоден із десяти слотів.",
			},
			Query: []queryParam{
				strQ("shared", "1 returns {groups, lists, refs}: every long list filter of a stream (1 KB of text or more) is cut down to its flag, "+
					"lists holds each distinct one once as {raw, values}, and each refs entry [group index, stream index, rules key, lists index] puts it back.").
					loc("1 возвращает {groups, lists, refs}: каждый длинный списочный фильтр потока (от 1 КБ текста) урезан до флага, "+
						"lists хранит каждый различный список один раз как {raw, values}, а запись refs [индекс кампании, индекс потока, ключ в rules, индекс в lists] возвращает его на место.",
						"1 повертає {groups, lists, refs}: кожен довгий списковий фільтр потоку (від 1 КБ тексту) урізано до прапорця, "+
							"lists зберігає кожен різний список один раз як {raw, values}, а запис refs [індекс кампанії, індекс потоку, ключ у rules, індекс у lists] повертає його на місце."),
				strQ("summary", "1 returns the short rows the campaigns list paints: id, name, status, number, folder, source, aliases, domain, section, the campaign link when it points at another campaign, and each stream as name, status and out.redirect. out.out is set only when that redirect is group. Rules, notes, parameters and long URLs are left out. summary wins over shared.").
					loc("1 возвращает короткие строки списка кампаний: id, имя, статус, номер, папка, источник, алиасы, домен, раздел, ссылка на другую кампанию, если она есть, и у каждого потока имя, статус и out.redirect. out.out есть только когда назначение — другая кампания. Правил, заметок, параметров и длинных URL нет. summary важнее shared.",
						"1 повертає короткі рядки списку кампаній: id, ім'я, статус, номер, папка, джерело, аліаси, домен, розділ, посилання на іншу кампанію, якщо воно є, і в кожного потоку ім'я, статус і out.redirect. out.out є лише коли призначення — інша кампанія. Правил, нотаток, параметрів і довгих URL немає. summary важливіше за shared."),
				strQ("hide_off", "1 leaves out campaigns whose status is off before the list is shaped. Any other value, and a missing parameter, returns them.").
					loc("1 не возвращает кампании с выключенным status, до того как список урезается. Любое другое значение и отсутствие параметра возвращают их.",
						"1 не повертає кампанії з вимкненим status, до того як список урізається. Будь-яке інше значення і відсутність параметра повертають їх."),
			},
			Response: []any{campaignSample},
			Errors:   []int{500},
		},
		"GET /api/groups/{id}": {
			ID: "get_campaign", Summary: "Read one campaign.", MCP: mcpRead,
			Description: "Returns one campaign the caller may see, with its streams and rules. Without the flows section the answer is one reference row: id, name, status and stream names, with redirect, out, domain_id and source_id empty. An unknown id and a campaign the caller may not see answer 404.",
			RU: docText{
				Summary:     "Одна кампания.",
				Description: "Возвращает одну кампанию, доступную вызывающему, вместе с потоками и правилами. Без раздела flows ответ — одна справочная строка: id, имя, статус и имена потоков, а redirect, out, domain_id и source_id пустые. Неизвестный id и кампания, которую вызывающий не видит, дают 404.",
			},
			UK: docText{
				Summary:     "Одна кампанія.",
				Description: "Повертає одну кампанію, доступну викликачу, разом із потоками і правилами. Без розділу flows відповідь — один довідковий рядок: id, ім'я, статус і імена потоків, а redirect, out, domain_id і source_id порожні. Невідомий id і кампанія, яку викликач не бачить, дають 404.",
			},
			Response: campaignSample,
			Errors:   []int{404, 500},
		},
		"PUT /api/groups": {
			ID: "replace_campaigns", Summary: "Replace the whole campaign list.",
			Description: "Replaces the campaigns of the current section with the array in the body; a campaign left out of the array is removed. " +
				"Needs the groups_replace key action. The answer is {\"status\":\"saved\"}. " +
				"Sending an empty array when stored campaigns exist returns 409; use DELETE /api/groups/{id} to remove them one by one. " +
				"A new campaign whose id is empty or a sequential stub (flow_0000, flow_0001, or flow followed by digits) is stored under a random 9-character id. An id the caller set is kept. A campaign already stored keeps its id.",
			RU: docText{
				Summary: "Заменить весь список кампаний.",
				Description: "Заменяет кампании текущего раздела массивом из тела; кампания, которой нет в массиве, удаляется. " +
					"Нужна галочка ключа groups_replace. Ответ — {\"status\":\"saved\"}. " +
					"Пустой массив при наличии сохранённых кампаний даёт 409; удаляйте по одной через DELETE /api/groups/{id}. " +
					"Новая кампания с пустым id или с заглушкой (flow_0000, flow_0001 или flow и цифры) сохраняется под случайным id из 9 знаков. Заданный вызывающим id остаётся. Уже сохранённая кампания сохраняет свой id.",
			},
			UK: docText{
				Summary: "Замінити весь список кампаній.",
				Description: "Замінює кампанії поточного розділу масивом із тіла; кампанія, якої немає в масиві, видаляється. " +
					"Потрібна позначка ключа groups_replace. Відповідь — {\"status\":\"saved\"}. " +
					"Порожній масив за наявності збережених кампаній дає 409; видаляйте по одній через DELETE /api/groups/{id}. " +
					"Нова кампанія з порожнім id або з заглушкою (flow_0000, flow_0001 чи flow і цифри) зберігається під випадковим id із 9 знаків. Заданий викликачем id лишається. Уже збережена кампанія зберігає свій id.",
			},
			Body:     campaignListBody,
			Example:  []any{campaignSample},
			Response: catalogSavedAnswer,
			Errors:   []int{400, 403, 409, 413, 500, 503},
		},
		"PUT /api/groups/{id}": {
			ID: "update_campaign", Summary: "Save one campaign.", MCP: mcpWrite,
			Description: "Replaces the campaign with this id, or adds it when it is new. " +
				"A different id in the body renames the stored campaign in one write: its place, section, owner and number stay, " +
				"and campaign links of other campaigns follow the new id. Clicks already logged keep the old id. " +
				"A new campaign whose id is empty or a sequential stub (flow_0000, flow_0001, or flow followed by digits) is stored under a random 9-character id; an id the caller set and a campaign already stored keep theirs. " +
				"A taken id answers 409; an id with spaces, /, ? or # answers 400; renaming a missing campaign answers 404. " +
				"A new campaign, such as a copy, whose default or stream (without offers and landings) still sends the click to a campaign link of the old Keitaro tracker " +
				"is saved with that destination as a link to the campaign of the same key here; the answer then also lists those campaigns under \"relinked\". " +
				"A caller who can see the campaign but cannot write it may still change only its streams when access.edit_streams is set and the access is not read-only. Any other change, omitting the campaign, or creating one, stays forbidden.",
			RU: docText{
				Summary: "Сохранить одну кампанию.",
				Description: "Заменяет кампанию с этим id или добавляет её, если такой ещё нет. " +
					"Другой id в теле переименовывает сохранённую кампанию одной записью: место, раздел, владелец и номер сохраняются, " +
					"ссылки других кампаний на неё переходят на новый id. Уже записанные клики остаются под старым id. " +
					"Новая кампания с пустым id или с заглушкой (flow_0000, flow_0001 или flow и цифры) сохраняется под случайным id из 9 знаков; заданный вызывающим id и уже сохранённая кампания остаются при своём. " +
					"Занятый id — 409, id с пробелом, /, ? или # — 400, переименование несуществующей кампании — 404. " +
					"Новая кампания, например копия, у которой умолчание или поток (без офферов и лендингов) всё ещё ведёт клик на ссылку кампании старого трекера Keitaro, " +
					"сохраняется с этим адресом как ссылкой на кампанию с тем же ключом здесь; тогда в ответе эти кампании перечислены ещё и в \"relinked\". " +
					"Вызывающий, который видит кампанию, но не может её править, может менять только её потоки, если в доступе задан edit_streams и доступ не read_only. Любое другое изменение, пропуск кампании или создание новой по-прежнему запрещены.",
			},
			UK: docText{
				Summary: "Зберегти одну кампанію.",
				Description: "Замінює кампанію з цим id або додає її, якщо такої ще немає. " +
					"Інший id у тілі перейменовує збережену кампанію одним записом: місце, розділ, власник і номер зберігаються, " +
					"посилання інших кампаній на неї переходять на новий id. Уже записані кліки лишаються під старим id. " +
					"Нова кампанія з порожнім id або з заглушкою (flow_0000, flow_0001 чи flow і цифри) зберігається під випадковим id із 9 знаків; заданий викликачем id і вже збережена кампанія лишаються при своєму. " +
					"Зайнятий id — 409, id із пробілом, /, ? або # — 400, перейменування неіснуючої кампанії — 404. " +
					"Нова кампанія, наприклад копія, у якої типове значення або потік (без офферів і лендингів) досі веде клік на посилання кампанії старого трекера Keitaro, " +
					"зберігається з цією адресою як посиланням на кампанію з тим самим ключем тут; тоді у відповіді ці кампанії перелічено ще й у \"relinked\". " +
					"Викликач, який бачить кампанію, але не може її правити, може змінювати лише її потоки, якщо в доступі задано edit_streams і доступ не read_only. Будь-яка інша зміна, пропуск кампанії або створення нової і далі заборонені.",
			},
			Body: objectBody("Campaign record. Key fields: id, name, status (boolean), aliases, redirect, uniq_method (legacy ip or cookie), " +
				"uniq_by (ip or ip_ua), uniq_cookie (boolean), uniq_seconds, weight (boolean), streams (list of streams with name, on, rules and out). " +
				"custom_url and custom_url_2 through custom_url_10 are labeled links {name, url}. name is required when url is set. An empty pair is omitted. custom_url_11 and custom_url2 without the underscore are rejected. " +
				"checker_1 (Notion), checker_2 (Google Play), checker_3 (the developer console, named after the developer) and checker_4 (the application card in the checker) are reserved {name, url} links that the checker binding fills; while the binding is on (link_campaigns in the checker settings) " +
				"a different pair answers 400, an empty one keeps the stored pair, and when it is off they are edited like custom_url."),
			Example:  campaignSample,
			Response: catalogSavedAnswer,
			Errors:   []int{400, 403, 404, 409, 413, 500, 503},
		},
		"DELETE /api/groups/{id}": {
			ID: "delete_campaign", Summary: "Delete one campaign.", MCP: mcpWrite,
			Description: "Removes the campaign with this id; a missing id answers 404.",
			RU: docText{
				Summary:     "Удалить одну кампанию.",
				Description: "Удаляет кампанию с этим id; если такого id нет, ответ 404.",
			},
			UK: docText{
				Summary:     "Видалити одну кампанію.",
				Description: "Видаляє кампанію з цим id; якщо такого id немає, відповідь 404.",
			},
			Response: catalogDeletedAnswer,
			Errors:   []int{400, 403, 404, 500, 503},
		},
		"GET /api/campaigns/{id}/postbacks": {
			ID: "get_campaign_postbacks", Summary: "Get the outbound postback templates of a campaign.", MCP: mcpRead,
			Description: "Returns the outbound postback templates stored on the campaign; an empty list when it has none.",
			RU: docText{
				Summary:     "Получить исходящие постбек-шаблоны кампании.",
				Description: "Возвращает исходящие постбек-шаблоны кампании; пустой список, если их нет.",
			},
			UK: docText{
				Summary:     "Отримати вихідні постбек-шаблони кампанії.",
				Description: "Повертає вихідні постбек-шаблони кампанії; порожній список, якщо їх немає.",
			},
			Response: []any{postbackSample},
			Errors:   []int{404, 500, 503},
		},
		"PUT /api/campaigns/{id}/postbacks": {
			ID: "set_campaign_postbacks", Summary: "Replace the outbound postback templates of a campaign.",
			Description: "Replaces the whole list of templates of the campaign. Each template needs an http or https url and at least one status; " +
				"the method is GET or POST, GET by default.",
			RU: docText{
				Summary: "Заменить исходящие постбек-шаблоны кампании.",
				Description: "Заменяет весь список шаблонов кампании. У каждого шаблона нужен адрес http или https и хотя бы один статус; " +
					"метод — GET или POST, по умолчанию GET.",
			},
			UK: docText{
				Summary: "Замінити вихідні постбек-шаблони кампанії.",
				Description: "Замінює весь список шаблонів кампанії. Кожен шаблон має мати адресу http або https і хоча б один статус; " +
					"метод — GET або POST, типово GET.",
			},
			Body: campaignPostbacksBody, MCP: mcpWrite,
			Example:  []any{postbackSample},
			Response: []any{postbackSample},
			Errors:   []int{400, 403, 404, 500, 503},
		},
		"GET /api/s2s": {
			ID: "get_s2s", Summary: "Get the server-to-server postback templates.", MCP: mcpRead,
			Description: "Returns the shared server-to-server postback templates of the current section; campaigns pick them by id.",
			RU: docText{
				Summary:     "Получить серверные (S2S) постбек-шаблоны.",
				Description: "Возвращает общие серверные постбек-шаблоны текущего раздела; кампании выбирают их по id.",
			},
			UK: docText{
				Summary:     "Отримати серверні (S2S) постбек-шаблони.",
				Description: "Повертає спільні серверні постбек-шаблони поточного розділу; кампанії обирають їх за id.",
			},
			Response: []any{postbackSample},
			Errors:   []int{500, 503},
		},
		"PUT /api/s2s": {
			ID: "set_s2s", Summary: "Replace the server-to-server postback templates.",
			Description: "Replaces the shared templates the caller sees in the current section with the array in the body; a template left out is removed, " +
				"unless a campaign still uses it (400). An empty id is derived from the template. Administrators only. The answer is the saved list.",
			RU: docText{
				Summary: "Заменить серверные (S2S) постбек-шаблоны.",
				Description: "Заменяет общие шаблоны, которые вызывающий видит в текущем разделе, массивом из тела; пропущенный шаблон удаляется, " +
					"если его не использует кампания (иначе 400). Пустой id строится из самого шаблона. Только для администраторов. Ответ — сохранённый список.",
			},
			UK: docText{
				Summary: "Замінити серверні (S2S) постбек-шаблони.",
				Description: "Замінює спільні шаблони, які викликач бачить у поточному розділі, масивом із тіла; пропущений шаблон видаляється, " +
					"якщо його не використовує кампанія (інакше 400). Порожній id будується із самого шаблону. Лише для адміністраторів. Відповідь — збережений список.",
			},
			Body:     s2sPostbacksBody,
			Example:  []any{postbackSample},
			Response: []any{postbackSample},
			Errors:   []int{400, 403, 500, 503},
		},
		"POST /api/domains/{id}/check": {
			ID: "check_domain", Summary: "Recheck one domain.", MCP: mcpWrite,
			Description: "Probes DNS and the engine answer for the host and stores the result on the domain record.",
			RU: docText{
				Summary:     "Перепроверить один домен.",
				Description: "Проверяет DNS и ответ движка для хоста и сохраняет результат в записи домена.",
			},
			UK: docText{
				Summary:     "Перевірити один домен ще раз.",
				Description: "Перевіряє DNS і відповідь рушія для хоста та зберігає результат у записі домену.",
			},
			Response: map[string]any{
				"id": "d1", "host": "go.example.com", "group": "Main", "role": "links",
				"ok": true, "checked": "2026-11-16T10:30:00Z", "campaigns": 2,
			},
			Errors: []int{403, 404, 409, 500, 503},
		},
		"GET /api/domains/connected": {
			ID: "list_connected_domains", Summary: "List domains that started answering.",
			Description: "Lists the domains that began to answer as this tracker and whose notice nobody has acknowledged yet: id, host and connected_at. " +
				"A caller sees only the domains the grants allow.",
			RU: docText{
				Summary: "Список доменов, которые начали отвечать.",
				Description: "Возвращает домены, которые стали отвечать как этот трекер и о которых ещё никто не подтвердил уведомление: id, host и connected_at. " +
					"Вызывающий видит только домены, которые разрешают его права.",
			},
			UK: docText{
				Summary: "Список доменів, які почали відповідати.",
				Description: "Повертає домени, які стали відповідати як цей трекер і про які ще ніхто не підтвердив сповіщення: id, host і connected_at. " +
					"Викликач бачить лише домени, які дозволяють його права.",
			},
			Response: []any{map[string]any{"id": "d1", "host": "go.example.com", "connected_at": "2026-11-16T10:30:00Z"}},
			Errors:   []int{500, 503},
		},
	}
}

// landingFileDocs documents the file and archive routes of a local landing.
func landingFileDocs() map[string]routeDoc {
	return map[string]routeDoc{
		"GET /api/landings/{id}/files": {
			ID: "list_landing_files", Summary: "List the files of a local landing.", MCP: mcpRead,
			Description: "Returns the files of the landing directory with path, size in bytes and last change time in UTC, sorted by path; an empty list when it holds none. Size and time are read from disk on every call.",
			RU: docText{
				Summary:     "Список файлов локального лендинга.",
				Description: "Возвращает файлы папки лендинга с путём, размером в байтах и временем последнего изменения в UTC, по порядку путей; пустой список, если файлов нет. Размер и время читаются с диска при каждом запросе.",
			},
			UK: docText{
				Summary:     "Список файлів локального лендінгу.",
				Description: "Повертає файли теки лендінгу зі шляхом, розміром у байтах і часом останньої зміни в UTC, за порядком шляхів; порожній список, якщо файлів немає. Розмір і час читаються з диска під час кожного запиту.",
			},
			Response: []any{
				map[string]any{"path": "css/style.css", "size": 512, "modified": "2026-11-16T09:30:00Z"},
				map[string]any{"path": "index.html", "size": 1024, "modified": "2026-11-16T09:30:00Z"},
			},
			Errors: []int{400, 404, 500, 503},
		},
		"POST /api/landings/{id}/archive": {
			ID: "upload_landing_archive", Summary: "Replace the files of a local landing with a zip archive.",
			Description: "Replaces the whole directory of the landing with the files of a zip archive and stores the detected entry file on the landing. " +
				"Send the zip as the request body (application/zip) or as the multipart form field file, up to 50 MiB and 2000 files; " +
				"one shared top-level folder is dropped. Needs the landing_files key action. The answer holds the file count and the entry.",
			RU: docText{
				Summary: "Заменить файлы локального лендинга zip-архивом.",
				Description: "Заменяет всю папку лендинга файлами zip-архива и сохраняет найденный входной файл в лендинге. " +
					"Архив передаётся телом запроса (application/zip) или полем file формы multipart, до 50 МиБ и 2000 файлов; " +
					"единственная общая папка верхнего уровня отбрасывается. Нужна галочка ключа landing_files. Ответ — число файлов и входной файл.",
			},
			UK: docText{
				Summary: "Замінити файли локального лендінгу zip-архівом.",
				Description: "Замінює всю теку лендінгу файлами zip-архіву й зберігає знайдений вхідний файл у лендінгу. " +
					"Архів передається тілом запиту (application/zip) або полем file форми multipart, до 50 МіБ і 2000 файлів; " +
					"єдина спільна тека верхнього рівня відкидається. Потрібна позначка ключа landing_files. Відповідь — кількість файлів і вхідний файл.",
			},
			Response: map[string]any{"files": 2, "entry": "index.html"},
			Errors:   []int{400, 403, 404, 500, 503},
		},
		"GET /api/landings/{id}/files/{path...}": {
			ID: "read_landing_file", Summary: "Read one text file of a local landing.", MCP: mcpRead,
			Description: "The answer is the raw file text, up to 2 MiB, not JSON.",
			RU: docText{
				Summary:     "Прочитать один текстовый файл локального лендинга.",
				Description: "Ответ — сырой текст файла, до 2 МиБ, не JSON.",
			},
			UK: docText{
				Summary:     "Прочитати один текстовий файл локального лендінгу.",
				Description: "Відповідь — сирий текст файлу, до 2 МіБ, не JSON.",
			},
			Response: "<!doctype html>\n<html><body>Promo</body></html>\n",
			Errors:   []int{400, 404, 413, 500, 503},
		},
		"PUT /api/landings/{id}/files/{path...}": {
			ID: "write_landing_file", Summary: "Replace one text file of a local landing.", MCP: mcpWrite,
			Description: "The request body is the raw file text (text/plain), up to 2 MiB. Needs the landing_files key action.",
			RU: docText{
				Summary:     "Заменить один текстовый файл локального лендинга.",
				Description: "Тело запроса — сырой текст файла (text/plain), до 2 МиБ. Нужна галочка ключа landing_files.",
			},
			UK: docText{
				Summary:     "Замінити один текстовий файл локального лендінгу.",
				Description: "Тіло запиту — сирий текст файлу (text/plain), до 2 МіБ. Потрібна позначка ключа landing_files.",
			},
			RawBody:  true,
			Example:  "<!doctype html>\n<html><body>Promo</body></html>\n",
			Response: catalogSavedAnswer,
			Errors:   []int{400, 403, 404, 413, 500, 503},
		},
		"DELETE /api/landings/{id}/files/{path...}": {
			ID: "delete_landing_file", Summary: "Delete one file of a local landing.",
			Description: "Removes one file of the landing directory; a file that is already gone is still a success. Needs the landing_files key action.",
			RU: docText{
				Summary:     "Удалить один файл локального лендинга.",
				Description: "Удаляет один файл из папки лендинга; уже отсутствующий файл тоже считается успехом. Нужна галочка ключа landing_files.",
			},
			UK: docText{
				Summary:     "Видалити один файл локального лендінгу.",
				Description: "Видаляє один файл із теки лендінгу; вже відсутній файл теж вважається успіхом. Потрібна позначка ключа landing_files.",
			},
			Response: catalogDeletedAnswer,
			Errors:   []int{400, 403, 404, 500, 503},
		},
	}
}

// spendSample is a saved cost entry as the spend routes show it.
var spendSample = map[string]any{
	"id": "1763300000000000000", "group_id": "promo", "zone": "Europe/Kyiv",
	"from": "2026-11-09T22:00:00Z", "to": "2026-11-10T22:00:00Z",
	"cents": 2550, "currency": "USD", "unique": false,
	"target": "stream", "target_id": "Default", "note": "facebook",
	"buckets": []any{map[string]any{"stream": "Default", "offer_id": "o1", "network_id": "n1", "cents": 2550}},
}

// spendDocs documents the cost routes of the campaigns.
func spendDocs() map[string]routeDoc {
	return map[string]routeDoc{
		"GET /api/spend": {
			ID: "list_spend", Summary: "List the saved campaign costs.",
			Description: "Returns the saved cost entries of the campaigns the caller may see, each with the amount split into stream and offer buckets. " +
				"A record may name where it sits (the campaign, one stream, or the campaign's traffic source) and carry one note. " +
				"A record saved when the form was a chip list may still carry tags; those labels are left in the file and shown joined into the note. " +
				"A record with neither is read as a cost of the whole campaign with an empty note. " +
				"Answers 403 when the caller may not see cost, without reading the file.",
			RU: docText{
				Summary: "Список сохранённых расходов кампаний.",
				Description: "Возвращает сохранённые записи расхода кампаний, которые видит вызывающий, каждую с разбивкой суммы по потокам и офферам. " +
					"У записи может быть назначение (кампания, один поток или источник этой кампании) и одна заметка. " +
					"Запись, сохранённая когда форма была списком меток, может ещё нести tags; эти метки остаются в файле и при показе склеиваются в заметку. " +
					"Запись без назначения и без заметки читается как расход всей кампании с пустой заметкой. " +
					"Если вызывающему расход скрыт, ответ 403, файл при этом не читается.",
			},
			UK: docText{
				Summary: "Список збережених витрат кампаній.",
				Description: "Повертає збережені записи витрат кампаній, які бачить викликач, кожну з розбивкою суми за потоками й оферами. " +
					"Запис може мати призначення (кампанія, один потік або джерело цієї кампанії) і одну нотатку. " +
					"Запис, збережений коли форма була списком міток, може ще нести tags; ці мітки лишаються у файлі і при показі склеюються в нотатку. " +
					"Запис без призначення і без нотатки читається як витрата всієї кампанії з порожньою нотаткою. " +
					"Якщо викликачу витрати приховані, відповідь 403, файл при цьому не читається.",
			},
			Response: []any{spendSample},
			Errors:   []int{403, 500},
		},
		"POST /api/spend": {
			ID: "create_spend", Summary: "Save the cost of a campaign for a period.",
			Description: "Saves the cost of one campaign for a closed period that ended in the past and started at most 21 days ago, and splits it by the clicks of that period. " +
				"target is campaign (the whole campaign, the same as omitting it), stream (one stream of this campaign, target_id is its name; the split keeps only that stream) or source (this campaign's traffic source, target_id is its id; the split stays the campaign split). " +
				"note is one text, at most 500 characters. A body that still sends tags and leaves note empty stores those labels as that one note and does not write tags. " +
				"The split is a snapshot and is not recomputed later. The first entry sets the currency of the campaign, and periods of one campaign must not overlap. " +
				"The amount has at most two decimals; the currency is USD, EUR, GBP, RUB or UAH. Answers 403 when the caller may not see cost or may not change the campaign, without writing the file.",
			RU: docText{
				Summary: "Сохранить расход кампании за период.",
				Description: "Сохраняет расход одной кампании за закрытый период, который закончился в прошлом и начался не раньше 21 дня назад, и делит его по кликам этого периода. " +
					"target — campaign (вся кампания, то же, что поле опущено), stream (один поток этой кампании, target_id — его имя; деление оставляет только этот поток) или source (источник этой кампании, target_id — его id; деление остаётся по кликам кампании). " +
					"note — одна заметка, не длиннее 500 символов. Тело, которое всё ещё присылает tags и оставляет note пустым, сохраняет эти метки одной заметкой и tags не пишет. " +
					"Разбивка — снимок, позже она не пересчитывается. Первая запись задаёт валюту кампании, периоды одной кампании не должны пересекаться. " +
					"В сумме не больше двух знаков после запятой; валюта — USD, EUR, GBP, RUB или UAH. Если вызывающему расход скрыт или кампанию менять нельзя, ответ 403, файл не пишется.",
			},
			UK: docText{
				Summary: "Зберегти витрату кампанії за період.",
				Description: "Зберігає витрату однієї кампанії за закритий період, який закінчився в минулому й почався не раніше ніж 21 день тому, та ділить її за кліками цього періоду. " +
					"target — campaign (вся кампанія, те саме, що поле пропущене), stream (один потік цієї кампанії, target_id — його ім'я; поділ лишає лише цей потік) або source (джерело цієї кампанії, target_id — його id; поділ лишається за кліками кампанії). " +
					"note — одна нотатка, не довша за 500 символів. Тіло, яке ще надсилає tags і лишає note порожнім, зберігає ці мітки однією нотаткою і tags не пише. " +
					"Розбивка — знімок, пізніше її не перераховують. Перший запис задає валюту кампанії, періоди однієї кампанії не повинні перетинатися. " +
					"У сумі не більше двох знаків після коми; валюта — USD, EUR, GBP, RUB або UAH. Якщо викликачу витрати приховані або кампанію змінювати не можна, відповідь 403, файл не пишеться.",
			},
			Body: objectBody("Cost entry. Fields: group_id, zone (IANA time zone, for example Europe/Kyiv), from and to (local time like 2026-11-10T00:00), " +
				"amount (text with at most two decimals), currency, unique (split by unique clicks), include_bots, " +
				"target (campaign, stream or source), target_id (stream name or source id), note (one text)."),
			Example: map[string]any{
				"group_id": "promo", "zone": "Europe/Kyiv", "from": "2026-11-10T00:00", "to": "2026-11-11T00:00",
				"amount": "25.50", "currency": "USD", "unique": false, "include_bots": false,
				"target": "stream", "target_id": "Default", "note": "facebook",
			},
			Status:   201,
			Response: spendSample,
			Errors:   []int{400, 403, 404, 500, 503, 504},
		},
		"DELETE /api/spend/{id}": {
			ID: "delete_spend", Summary: "Delete one saved campaign cost.",
			Description: "Removes one saved cost entry by id; the other entries keep their buckets. The answer is empty (204).",
			RU: docText{
				Summary:     "Удалить одну сохранённую запись расхода.",
				Description: "Удаляет одну сохранённую запись расхода по id; остальные записи сохраняют свои доли. Ответ пустой (204).",
			},
			UK: docText{
				Summary:     "Видалити один збережений запис витрат.",
				Description: "Видаляє один збережений запис витрат за id; інші записи зберігають свої частки. Відповідь порожня (204).",
			},
			Status: 204,
			Errors: []int{403, 404, 500, 503},
		},
	}
}

// boardSample is a panel section as the board routes show it.
var boardSample = map[string]any{"id": "sales", "name": "Sales", "icon": "wallet", "icon_color": "profit"}

// boardPickFields is the sentence about the record lists shared by the import and move requests.
const boardPickFields = "campaigns, offers, landings, networks, sources and s2s are lists of record ids; a list left out picks nothing."

// boardCountsSample is a sample of the per-kind counters of a board import or move.
var boardCountsSample = map[string]any{"campaigns": 1, "offers": 1, "landings": 0, "networks": 0, "sources": 0, "s2s": 0}

// boardDocs documents the panel section (board) routes.
func boardDocs() map[string]routeDoc {
	return map[string]routeDoc{
		"GET /api/boards": {
			ID: "list_boards", Summary: "List the panel sections (boards) the caller may see.", MCP: mcpRead,
			Description: "Returns the sections the caller may open, the current section, the default one and whether the caller can switch between them. " +
				"The section of a request comes from the X-Emtds-Board header. A user who may open no section gets empty items, current and default_id; " +
				"the section data routes then answer 403 no boards.",
			RU: docText{
				Summary: "Список разделов панели (boards), доступных вызывающему.",
				Description: "Возвращает разделы, которые вызывающий может открыть, текущий и стандартный разделы и признак, можно ли между ними переключаться. " +
					"Раздел запроса берётся из заголовка X-Emtds-Board. Пользователь без доступных разделов получает пустые items, current и default_id; " +
					"маршруты с данными раздела тогда отвечают 403 no boards.",
			},
			UK: docText{
				Summary: "Список розділів панелі (boards), доступних викликачу.",
				Description: "Повертає розділи, які викликач може відкрити, поточний і типовий розділи та ознаку, чи можна між ними перемикатися. " +
					"Розділ запиту береться із заголовка X-Emtds-Board. Користувач без доступних розділів отримує порожні items, current і default_id; " +
					"маршрути з даними розділу тоді відповідають 403 no boards.",
			},
			Response: map[string]any{
				"items": []any{
					map[string]any{"id": "main", "name": "По умолчанию", "include_all": true},
					boardSample,
				},
				"current": "main", "default_id": "main", "switchable": true,
			},
			Errors: []int{500},
		},
		"POST /api/boards": {
			ID: "create_board", Summary: "Create a panel section.",
			Description: "Adds a section; its id is built from the name. The main section cannot be created again. " +
				"Needs the boards key action. Administrators only.",
			RU: docText{
				Summary:     "Создать раздел панели.",
				Description: "Добавляет раздел; его id строится из названия. Основной раздел создать повторно нельзя. Нужна галочка ключа boards. Только для администраторов.",
			},
			UK: docText{
				Summary:     "Створити розділ панелі.",
				Description: "Додає розділ; його id будується з назви. Основний розділ створити повторно не можна. Потрібна позначка ключа boards. Лише для адміністраторів.",
			},
			Body:     objectBody("Section. Fields: name (required), icon (an icon key), icon_color (a tint key)."),
			Example:  map[string]any{"name": "Sales", "icon": "wallet", "icon_color": "profit"},
			Status:   201,
			Response: boardSample,
			Errors:   []int{400, 403, 503},
		},
		"PUT /api/boards/order": {
			ID: "order_boards", Summary: "Save the order of the panel sections.",
			Description: "Saves the order of the sections; ids lists every section except main exactly once, main always stays first. " +
				"Needs the boards key action. Administrators only.",
			RU: docText{
				Summary:     "Сохранить порядок разделов панели.",
				Description: "Сохраняет порядок разделов; ids перечисляет каждый раздел, кроме main, ровно один раз, main всегда остаётся первым. Нужна галочка ключа boards. Только для администраторов.",
			},
			UK: docText{
				Summary:     "Зберегти порядок розділів панелі.",
				Description: "Зберігає порядок розділів; ids перелічує кожен розділ, крім main, рівно один раз, main завжди лишається першим. Потрібна позначка ключа boards. Лише для адміністраторів.",
			},
			Body:    objectBody("Order. Field: ids, the section ids in the new order without main."),
			Example: map[string]any{"ids": []any{"sales"}},
			Response: map[string]any{"items": []any{
				map[string]any{"id": "main", "name": "По умолчанию", "include_all": true},
				boardSample,
			}},
			Errors: []int{400, 403, 503},
		},
		"PATCH /api/boards/{id}": {
			ID: "update_board", Summary: "Change one panel section.",
			Description: "Changes the name, icon, icon tint or, on the main section only, include_all; a field left out stays as it is. " +
				"The main section cannot be renamed. Needs the boards key action. Administrators only.",
			RU: docText{
				Summary: "Изменить один раздел панели.",
				Description: "Меняет название, значок, цвет значка или, только у основного раздела, include_all; пропущенное поле остаётся как было. " +
					"Основной раздел переименовать нельзя. Нужна галочка ключа boards. Только для администраторов.",
			},
			UK: docText{
				Summary: "Змінити один розділ панелі.",
				Description: "Змінює назву, значок, колір значка або, лише в основного розділу, include_all; пропущене поле лишається як було. " +
					"Основний розділ перейменувати не можна. Потрібна позначка ключа boards. Лише для адміністраторів.",
			},
			Body:     objectBody("Changes. Optional fields: name, icon, icon_color (an empty string clears it), include_all (boolean, main only)."),
			Example:  map[string]any{"name": "Sales team", "icon": "wallet"},
			Response: map[string]any{"id": "sales", "name": "Sales team", "icon": "wallet", "icon_color": "profit"},
			Errors:   []int{400, 403, 404, 503},
		},
		"DELETE /api/boards/{id}": {
			ID: "delete_board", Summary: "Delete one panel section.",
			Description: "Removes an empty section; a section that still holds records answers 409 and the main section cannot be deleted. " +
				"Needs the boards key action. Administrators only.",
			RU: docText{
				Summary: "Удалить один раздел панели.",
				Description: "Удаляет пустой раздел; раздел с записями даёт 409, а основной раздел удалить нельзя. " +
					"Нужна галочка ключа boards. Только для администраторов.",
			},
			UK: docText{
				Summary: "Видалити один розділ панелі.",
				Description: "Видаляє порожній розділ; розділ із записами дає 409, а основний розділ видалити не можна. " +
					"Потрібна позначка ключа boards. Лише для адміністраторів.",
			},
			Response: catalogDeletedAnswer,
			Errors:   []int{400, 403, 404, 409, 500, 503},
		},
		"PUT /api/boards/{id}/members": {
			ID: "set_board_members", Summary: "Replace the members of a panel section.",
			Description: "Replaces the member list of the section; each member is a user id with the role read, edit or created, listed once. " +
				"The board_ids of each affected user is rebuilt from the sections other than the main one where the user is a member; " +
				"the main section of a user (no_main_board) never changes here. Needs the boards key action. Administrators only. The answer is the section with its members.",
			RU: docText{
				Summary: "Заменить участников раздела панели.",
				Description: "Заменяет список участников раздела; участник — id пользователя с ролью read, edit или created, каждый один раз. " +
					"board_ids каждого затронутого пользователя пересобирается из разделов, кроме основного, где он участник; " +
					"основной раздел пользователя (no_main_board) здесь не меняется. Нужна галочка ключа boards. Только для администраторов. Ответ — раздел с участниками.",
			},
			UK: docText{
				Summary: "Замінити учасників розділу панелі.",
				Description: "Замінює список учасників розділу; учасник — id користувача з роллю read, edit або created, кожен один раз. " +
					"board_ids кожного зачепленого користувача перебудовується з розділів, крім основного, де він учасник; " +
					"основний розділ користувача (no_main_board) тут не змінюється. Потрібна позначка ключа boards. Лише для адміністраторів. Відповідь — розділ з учасниками.",
			},
			Body:    objectBody("Members. Field: members, a list of {user_id, role}."),
			Example: map[string]any{"members": []any{map[string]any{"user_id": "u1", "role": "edit"}}},
			Response: map[string]any{
				"id": "sales", "name": "Sales", "icon": "wallet", "icon_color": "profit",
				"members": []any{map[string]any{"user_id": "u1", "role": "edit"}},
			},
			Errors: []int{400, 403, 404, 500, 503},
		},
		"POST /api/boards/{id}/assign": {
			ID: "assign_board_items", Summary: "Set the records of a panel section.",
			Description: "Sets the full composition of the section: the listed campaigns, folders, group labels and record ids are put into it, " +
				"and records that were in it but are not listed go back to the main section. Records of other sections are not touched. " +
				"The main section cannot be assigned. Needs the boards key action. Administrators only.",
			RU: docText{
				Summary: "Задать записи раздела панели.",
				Description: "Задаёт полный состав раздела: перечисленные кампании, папки, метки групп и id записей переносятся в него, " +
					"а записи, которые были в нём, но не перечислены, возвращаются в основной раздел. Записи других разделов не затрагиваются. " +
					"Основному разделу состав задать нельзя. Нужна галочка ключа boards. Только для администраторов.",
			},
			UK: docText{
				Summary: "Задати записи розділу панелі.",
				Description: "Задає повний склад розділу: перелічені кампанії, теки, мітки груп та id записів переносяться до нього, " +
					"а записи, які були в ньому, але не перелічені, повертаються в основний розділ. Записи інших розділів не зачіпаються. " +
					"Основному розділу склад задати не можна. Потрібна позначка ключа boards. Лише для адміністраторів.",
			},
			Body: objectBody("Composition. Fields: folders (campaign folders), groups (label lists under offers, landings, networks and sources), " +
				"ids (id lists under campaigns, offers, landings, networks, sources and s2s)."),
			Example: map[string]any{
				"folders": []any{"Spring"},
				"groups":  map[string]any{"offers": []any{"Spring"}},
				"ids":     map[string]any{"campaigns": []any{"promo"}, "landings": []any{"l1"}},
			},
			Response: catalogSavedAnswer,
			Errors:   []int{400, 403, 404, 500},
		},
		"POST /api/boards/import": {
			ID: "import_board_items", Summary: "Copy records from another panel section into the current one.",
			Description: "Copies the picked records from the section named in from into the section of the request (the X-Emtds-Board header). " +
				"The copies get new ids and their links are remapped; a record that already exists in the target and a link that cannot be kept are reported in dropped. " +
				boardPickFields + " Needs the boards key action. " +
				"A non-empty list is 403 when its panel section is closed: campaigns and s2s need flows, offers need offers, landings need landings, networks need networks, sources need sources.",
			RU: docText{
				Summary: "Скопировать записи из другого раздела панели в текущий.",
				Description: "Копирует выбранные записи из раздела from в раздел запроса (заголовок X-Emtds-Board). " +
					"Копии получают новые id, их связи переназначаются; запись, которая уже есть в целевом разделе, и связь, которую нельзя сохранить, попадают в dropped. " +
					"campaigns, offers, landings, networks, sources и s2s — списки id записей; пропущенный список ничего не выбирает. Нужна галочка ключа boards. " +
					"Непустой список даёт 403, если его раздел закрыт: campaigns и s2s требуют flows, offers — offers, landings — landings, networks — networks, sources — sources.",
			},
			UK: docText{
				Summary: "Скопіювати записи з іншого розділу панелі в поточний.",
				Description: "Копіює вибрані записи з розділу from до розділу запиту (заголовок X-Emtds-Board). " +
					"Копії отримують нові id, їхні зв'язки перепризначаються; запис, який уже є в цільовому розділі, і зв'язок, який не можна зберегти, потрапляють у dropped. " +
					"campaigns, offers, landings, networks, sources і s2s — списки id записів; пропущений список нічого не вибирає. Потрібна позначка ключа boards. " +
					"Непорожній список дає 403, якщо його розділ закритий: campaigns і s2s потребують flows, offers — offers, landings — landings, networks — networks, sources — sources.",
			},
			Body: objectBody("Pick. Fields: from (source section id), " + boardPickFields),
			Example: map[string]any{
				"from": "sales", "campaigns": []any{"promo"}, "offers": []any{"o1"},
			},
			Response: map[string]any{
				"copied": boardCountsSample,
				"map": map[string]any{
					"campaigns": map[string]any{"promo": "flow2"},
					"offers":    map[string]any{"o1": "5"},
				},
				"dropped": []any{map[string]any{"kind": "campaigns", "id": "promo", "reason": "campaign not copied"}},
			},
			Errors: []int{400, 403, 500, 503},
		},
		"POST /api/boards/move": {
			ID: "move_board_items", Summary: "Move records from the current panel section into another one.",
			Description: "Moves the picked records from the section of the request (the X-Emtds-Board header) into the section named in to; ids stay the same. " +
				"A link between campaigns that ends up in different sections is cleared and reported in dropped. " +
				boardPickFields + " Needs the boards key action. " +
				"A non-empty list is 403 when its panel section is closed: campaigns and s2s need flows, offers need offers, landings need landings, networks need networks, sources need sources.",
			RU: docText{
				Summary: "Переместить записи из текущего раздела панели в другой.",
				Description: "Перемещает выбранные записи из раздела запроса (заголовок X-Emtds-Board) в раздел to; id остаются прежними. " +
					"Связь между кампаниями, которые оказываются в разных разделах, сбрасывается и попадает в dropped. " +
					"campaigns, offers, landings, networks, sources и s2s — списки id записей; пропущенный список ничего не выбирает. Нужна галочка ключа boards. " +
					"Непустой список даёт 403, если его раздел закрыт: campaigns и s2s требуют flows, offers — offers, landings — landings, networks — networks, sources — sources.",
			},
			UK: docText{
				Summary: "Перемістити записи з поточного розділу панелі в інший.",
				Description: "Переміщує вибрані записи з розділу запиту (заголовок X-Emtds-Board) до розділу to; id лишаються тими самими. " +
					"Зв'язок між кампаніями, які опиняються в різних розділах, скидається й потрапляє в dropped. " +
					"campaigns, offers, landings, networks, sources і s2s — списки id записів; пропущений список нічого не вибирає. Потрібна позначка ключа boards. " +
					"Непорожній список дає 403, якщо його розділ закритий: campaigns і s2s потребують flows, offers — offers, landings — landings, networks — networks, sources — sources.",
			},
			Body: objectBody("Pick. Fields: to (target section id), " + boardPickFields),
			Example: map[string]any{
				"to": "sales", "campaigns": []any{"promo"}, "offers": []any{"o1"},
			},
			Response: map[string]any{
				"moved":   boardCountsSample,
				"dropped": []any{map[string]any{"kind": "campaigns", "id": "promo", "reason": "campaign not copied"}},
			},
			Errors: []int{400, 403, 500, 503},
		},
	}
}
