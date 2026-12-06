package admin

import "net/http"

// partnerRouteDocs documents the partners routes: the driver list, the rows per network, the
// save of a driver and its key, and the statistics report. All of them are cookie-only because
// they carry or guard partner keys. The samples are invented; the key is the placeholder em_example.
func partnerRouteDocs() map[string]routeDoc {
	row := map[string]any{
		"network_id": "3", "name": "Q3.network", "template_slug": "q3-network",
		"driver_id": "affise", "driver_title": "Affise", "site": "q3", "site_title": "Q3", "base_url": "", "enabled": true,
		"caps": map[string]any{
			"balance": true, "stats": true, "conversions": true, "offers": true,
			"stats_slices": []string{"getbydate", "getbyhour", "getbysub", "custom"},
			"needs_login": false, "auth": "header",
		},
		"show_balance": true, "has_token": true, "has_login": false, "status": "ok", "age": 120,
		"balance": map[string]any{"USD": 1250.5}, "hold": map[string]any{"USD": 300}, "available": map[string]any{"USD": 950.5},
	}
	return map[string]routeDoc{
		"GET /api/partner-drivers": cookieDoc("list_partner_drivers",
			docOf("List the partner drivers.",
				"Returns id, title, auth, needs_login, balance, stats, sites and base_url_mode of every registered engine, sorted by title. A site may include host, the fixed API host of that cabinet. base_url_mode is optional or required when the cabinet origin is typed in the integration, and absent when the host is fixed in the driver."),
			docOf("Список драйверов партнёрок.",
				"Возвращает id, title, auth, needs_login, balance, stats, sites и base_url_mode каждого зарегистрированного движка, по названию. У площадки может быть host — зашитый хост API этого кабинета. base_url_mode равен optional или required, если адрес кабинета вводится в интеграции, и отсутствует, если хост зашит в драйвере."),
			docOf("Перелік драйверів партнерок.",
				"Повертає id, title, auth, needs_login, balance, stats, sites і base_url_mode кожного зареєстрованого рушія, за назвою. У майданчика може бути host — зашитий хост API цього кабінету. base_url_mode дорівнює optional або required, якщо адресу кабінету вводять в інтеграції, і відсутній, якщо хост зашитий у драйвері.")).
			withResponse([]map[string]any{
				{"id": "affise", "title": "Affise", "auth": "header", "needs_login": false, "balance": true, "stats": true,
					"conversions": true, "offers": true, "stats_slices": []string{"getbydate", "getbyhour", "getbysub", "custom"},
					"base_url_mode": "optional",
					"sites": []map[string]any{{"id": "q3", "title": "Q3", "host": "api-nsqnetwork.affise.com"}, {"id": "gulfstream", "title": "Gulfstream", "host": "api-gulfstream.affise.com"}, {"id": "kultra", "title": "Kultra", "host": "api-kultra.affise.com"}, {"id": "3snet", "title": "3snet", "host": "api-3snet.affise.com"}, {"id": "limitedclub", "title": "Limited Club", "host": "api-limitedclub.affise.com"}, {"id": "triangles", "title": "Triangles", "host": "api-triangles.affise.com"}, {"id": "slotscity", "title": "Affiliate City", "host": "api-slotscity.affise.com"}}},
				{"id": "xbet", "title": "1xBet / Melbet", "auth": "query", "needs_login": false, "balance": false, "stats": true,
					"conversions": false, "offers": false,
					"sites": []map[string]any{{"id": "1xbet", "title": "1xBet", "host": "1xpartners.com"}, {"id": "melbet", "title": "Melbet", "host": "melbetpartners.com"}}},
				{"id": "scaleo", "title": "Scaleo", "auth": "query", "needs_login": false, "balance": true, "stats": true,
					"conversions": true, "offers": true, "base_url_mode": "optional",
					"sites": []map[string]any{{"id": "city-affiliate", "title": "City Affiliate", "host": "cityaffiliate.sclapi.com"}, {"id": "tandem", "title": "Tandem", "host": "tndm.sclapi.com"}, {"id": "jacklead", "title": "Jacklead", "host": "kingspartner.sclapi.com"}, {"id": "snakex", "title": "SnakeX", "host": "snakex.sclapi.com"}}},
				{"id": "cellxpert", "title": "Cellxpert", "auth": "header", "needs_login": true, "balance": false, "stats": true,
					"conversions": true, "offers": false, "base_url_mode": "optional",
					"sites": []map[string]any{{"id": "coolaffs", "title": "Coolaffs", "host": "track.coolaffs.com"}, {"id": "fcp", "title": "FCP", "host": "go.firstclass-partners.com"}}},
				{"id": "alanbase", "title": "Alanbase", "auth": "header", "needs_login": false, "balance": false, "stats": true,
					"conversions": true, "offers": true, "base_url_mode": "optional",
					"sites": []map[string]any{{"id": "fcp-latam", "title": "FCP Latam", "host": "firstclasspartners.api.alanbase.com"}}},
				{"id": "vortex", "title": "Vortex", "auth": "header", "needs_login": false, "balance": true, "stats": true,
					"conversions": true, "offers": true},
				{"id": "gambit", "title": "Gambit", "auth": "header", "needs_login": false, "balance": false, "stats": true,
					"conversions": true, "offers": false},
				{"id": "1win", "title": "1win", "auth": "header", "needs_login": false, "balance": false, "stats": true,
					"conversions": false, "offers": true, "stats_slices": []string{"days", "countries", "sources", "links", "total"},
					"sites": []map[string]any{{"id": "1win", "title": "1win.run", "host": "1w.run"}}},
				{"id": "lgaming", "title": "LGaming", "auth": "header", "needs_login": false, "balance": false, "stats": true,
					"conversions": false, "offers": false,
					"sites": []map[string]any{{"id": "lgaming", "title": "Lgaming.com", "host": "lgdevunlock.com"}}},
			}),
		"GET /api/partners": cookieDoc("list_partners",
			docOf("List the networks with their partner driver and balance.",
				"One row per network the caller may see: the network's board and the networks grant. A network the caller may not see is left out. "+
					"Fields: driver_id, driver_title, site, site_title, base_url, enabled, caps, show_balance, has_token, has_login, status, age and the balance, hold and available maps by currency. "+
					"cabinets lists extra cabinets of the same engine (id, base_url, has_token, has_login) and never a key. The three maps are the sum of the first cabinet and those extras, by currency; a rate is not added. An engine without a balance method leaves the maps null. "+
					"Without integrations_balance the balance maps are omitted. When profit is hidden, balance, hold, available, profit, payouts and the money columns of driver extras are omitted. A secret is never returned. 500 when the catalog cannot be read."),
			docOf("Сети с драйвером партнёрки и балансом.",
				"По строке на сеть, которую вызывающий видит: доска сети и грант networks. Невидимая сеть в список не входит. "+
					"Поля: driver_id, driver_title, site, site_title, base_url, enabled, caps, show_balance, has_token, has_login, status, age и карты balance, hold и available по валютам. "+
					"cabinets — дополнительные кабинеты того же движка (id, base_url, has_token, has_login), без ключа. Три карты — сумма первого кабинета и этих дополнительных по коду валюты; процент не складывается. У движка без метода баланса карты null. "+
					"Без раздела integrations_balance карты баланса не отдаются. При скрытом profit убираются balance, hold, available, profit, payouts и денежные колонки extra драйвера. Секреты не возвращаются. 500, если каталог не прочитался."),
			docOf("Мережі з драйвером партнерки та балансом.",
				"По рядку на мережу, яку викликач бачить: дошка мережі і грант networks. Невидима мережа до списку не входить. "+
					"Поля: driver_id, driver_title, site, site_title, base_url, enabled, caps, show_balance, has_token, has_login, status, age і мапи balance, hold та available за валютами. "+
					"cabinets — додаткові кабінети того самого рушія (id, base_url, has_token, has_login), без ключа. Три мапи — сума першого кабінету і цих додаткових за кодом валюти; відсоток не складається. У рушія без методу балансу мапи null. "+
					"Без розділу integrations_balance мапи балансу не віддаються. За прихованого profit прибираються balance, hold, available, profit, payouts і грошові колонки extra драйвера. Секрети не повертаються. 500, якщо каталог не прочитався.")).
			withResponse([]any{row}),
		"GET /api/partners/totals": cookieDoc("get_partner_totals",
			docOf("USD totals of partner balances across connected networks.",
				"Sums balance, hold and available separately in USD from the last snapshots of the networks this session may see. Extra cabinets of one network are included by currency. Requires integrations_balance. Currencies with no ECB rate in Frankfurter are skipped and listed in missing_currencies; that sum is null, not zero. When the rate feed is down, USD still sums at rate 1 and every other currency is missing. A hidden profit group omits the sums."),
			docOf("Сводные балансы партнёрок в USD.",
				"Складывает balance, hold и available по отдельности в USD из последних снимков сетей, которые видит эта сессия. Дополнительные кабинеты одной сети входят в сумму по валюте. Нужен раздел integrations_balance. Валюты без курса Frankfurter не входят в суммы и перечисляются в missing_currencies; такая сумма null, не ноль. Если лента курсов недоступна, USD всё равно считается по курсу 1, остальные валюты попадают в missing. При скрытой группе profit суммы не отдаются."),
			docOf("Підсумкові баланси партнерок у USD.",
				"Складає balance, hold і available окремо в USD із останніх знімків мереж, які бачить ця сесія. Додаткові кабінети однієї мережі входять у суму за валютою. Потрібен розділ integrations_balance. Валюти без курсу Frankfurter не входять у суми й перелічуються в missing_currencies; така сума null, не нуль. Якщо стрічка курсів недоступна, USD усе одно рахується за курсом 1, решта валют потрапляє в missing. За прихованої групи profit суми не віддаються.")).
			withResponse(map[string]any{
				"balance_usd": 2100.25, "hold_usd": 310, "available_usd": 1790.25,
				"missing_currencies": []string{"KZT"}, "rates_date": "2026-12-01",
			}),
		"PUT /api/partners/{id}": cookieDoc("put_partner",
			docOf("Save the engine, the site, the integration flag and the key of one network.",
				"The environment owner, or an access with manage_partner_accounts that is not read-only. A network outside the caller's networks grant is 404. Body driver_id (empty clears it; a legacy id such as affise-q3 means the engine affise with the site q3), site (one of the sites of the engine), base_url (https origin, no path, query, fragment or userinfo; empty clears it), enabled, token, login, login_set, show_balance, template_slug and cabinets. cabinets is the extra cabinets of the same engine: each has id, token, login, login_set and base_url. Omit cabinets to keep them; an empty array clears them. The first cabinet stays in token, login and base_url. An empty or masked token keeps the stored one; an empty login clears it only with login_set true. "+
					"A new or cleared engine, a new site and a new base_url erase the stored token and login. 400 for an unknown driver_id, a site the engine does not have, a base_url the engine does not use, a base_url that is not an https origin, or a token without a driver; 404 for an unknown network; 503 when the settings file is not set. Answers with the row."),
			docOf("Сохранение движка, площадки, адреса кабинета, флага интеграции и ключа одной сети.",
				"Владелец окружения или доступ с manage_partner_accounts без read_only. Сеть вне гранта networks вызывающего — 404. Тело: driver_id (пустой снимает выбор; старый id вроде affise-q3 значит движок affise и площадку q3), site (одна из площадок движка), base_url (origin https без пути, query, фрагмента и userinfo; пустой стирает), enabled, token, login, login_set, show_balance, template_slug и cabinets. cabinets — дополнительные кабинеты того же движка: у каждого id, token, login, login_set и base_url. Пропущенный cabinets оставляет список; пустой массив стирает его. Первый кабинет остаётся в token, login и base_url. Пустой или замаскированный token оставляет прежний; пустой login стирает его только при login_set равном true. "+
					"Новый или снятый движок, новая площадка и новый base_url стирают сохранённые token и login. 400 при неизвестном driver_id, площадке, которой нет у движка, base_url, который движок не принимает, base_url не в виде origin https, или токене без движка; 404 для неизвестной сети; 503, если файл настроек не задан. Ответ — строка сети."),
			docOf("Збереження рушія, майданчика, адреси кабінету, прапора інтеграції та ключа однієї мережі.",
				"Власник середовища або доступ з manage_partner_accounts без read_only. Мережа поза грантом networks викликача — 404. Тіло: driver_id (порожній знімає вибір; старий id на кшталт affise-q3 означає рушій affise і майданчик q3), site (один із майданчиків рушія), base_url (origin https без шляху, query, фрагмента і userinfo; порожній стирає), enabled, token, login, login_set, show_balance, template_slug і cabinets. cabinets — додаткові кабінети того самого рушія: у кожного id, token, login, login_set і base_url. Пропущений cabinets лишає список; порожній масив стирає його. Перший кабінет лишається в token, login і base_url. Порожній або замаскований token залишає попередній; порожній login стирає його лише з login_set, рівним true. "+
					"Новий або знятий рушій, новий майданчик і новий base_url стирають збережені token і login. 400 за невідомого driver_id, майданчика, якого немає в рушія, base_url, якого рушій не приймає, base_url не у вигляді origin https, або токена без рушія; 404 для невідомої мережі; 503, якщо файл налаштувань не заданий. Відповідь — рядок мережі.")).
			withBody(objectBody("driver_id, site, base_url, enabled, token, login, login_set, show_balance, template_slug, cabinets"),
				map[string]any{"driver_id": "affise", "site": "q3", "base_url": "https://cabinet.example", "enabled": true, "token": "em_example", "show_balance": true,
					"cabinets": []map[string]any{{"id": "c2", "token": "em_example", "base_url": "https://other.example"}}},
				http.StatusBadRequest, http.StatusNotFound, http.StatusServiceUnavailable).
			withResponse(row),
		"GET /api/partners/{id}/stats": cookieDoc("get_partner_stats",
			docOf("Statistics report of one network from its partner.",
				"Query from and to, YYYY-MM-DD; the default is the last seven days, at most 93. An unknown network and a network the caller may not see answer 404 not found. "+
					"404 with code no_method when the driver has no report; 409 when the integration is off, without a token or without a site; 502 when the partner refuses or changes its format. "+
					"When profit is hidden, profit and the money columns of extras are cleared; the date, the currency and the other columns stay."),
			docOf("Отчёт статистики одной сети у партнёрки.",
				"Параметры from и to, YYYY-MM-DD; по умолчанию последние семь дней, не больше 93. Неизвестная сеть и сеть, которую вызывающий не видит, отвечают 404 not found. "+
					"404 с кодом no_method, если у драйвера нет отчёта; 409 при выключенной интеграции, без токена или без площадки; 502, если партнёр отказал или сменил формат. "+
					"При скрытом profit очищаются profit и денежные колонки extra; дата, валюта и остальные колонки остаются."),
			docOf("Звіт статистики однієї мережі в партнерки.",
				"Параметри from і to, YYYY-MM-DD; за замовчуванням останні сім днів, не більше 93. Невідома мережа і мережа, яку викликач не бачить, відповідають 404 not found. "+
					"404 з кодом no_method, якщо в драйвера немає звіту; 409 за вимкненої інтеграції, без токена або без майданчика; 502, якщо партнер відмовив або змінив формат. "+
					"За прихованого profit очищаються profit і грошові колонки extra; дата, валюта й решта колонок лишаються.")).
			withResponse(map[string]any{"network_id": "3", "driver_id": "affise", "slice": "getbydate", "from": "2026-11-25", "to": "2026-12-01",
				"rows": []map[string]any{{"date": "2026-12-01", "currency": "USD", "profit": "12.50"}}}),
		"GET /api/partners/{id}/conversions": cookieDoc("get_partner_conversions",
			docOf("Conversions report of one network from its partner.",
				"Query from and to, YYYY-MM-DD. An unknown network and a network the caller may not see answer 404 not found. The other errors match statistics. "+
					"When profit is hidden, payouts are cleared and status, currency, country and the date stay."),
			docOf("Отчёт конверсий одной сети у партнёрки.",
				"Параметры from и to, YYYY-MM-DD. Неизвестная сеть и сеть, которую вызывающий не видит, отвечают 404 not found. Остальные ошибки те же, что у статистики. "+
					"При скрытом profit очищается payouts, а status, валюта, страна и дата остаются."),
			docOf("Звіт конверсій однієї мережі в партнерки.",
				"Параметри from і to, YYYY-MM-DD. Невідома мережа і мережа, яку викликач не бачить, відповідають 404 not found. Решта помилок ті самі, що у статистики. "+
					"За прихованого profit очищається payouts, а status, валюта, країна і дата лишаються.")).
			withResponse(map[string]any{"network_id": "3", "driver_id": "affise", "from": "2026-11-25", "to": "2026-12-01",
				"rows": []map[string]any{{"id": "c1", "status": "confirmed", "payouts": "12.50", "currency": "USD"}}}),
		"GET /api/partners/{id}/balance": cookieDoc("get_partner_balance",
			docOf("Live balance of one network from its partner.",
				"An unknown network and a network the caller may not see answer 404 not found. 404 with code no_method when the driver has no balance; 409 when the integration is off, without a token or without a site; 502 with params.partner_status (auth_error, format_changed, platform_error, stale) on a failed sync. "+
					"The maps are the sum of every cabinet of the network that has a balance; an engine without the method answers no_method and does not invent a zero. "+
					"A caller who is not read-only syncs first and the snapshot is updated. A read-only access gets the stored snapshot and does not call the partner. "+
					"When profit is hidden, the balance maps are omitted. Needs integrations_balance."),
			docOf("Живой баланс одной сети у партнёрки.",
				"Неизвестная сеть и сеть, которую вызывающий не видит, отвечают 404 not found. 404 с кодом no_method, если у движка нет баланса; 409 при выключенной интеграции, без токена или без площадки; 502 с params.partner_status (auth_error, format_changed, platform_error, stale) при неудачном синке. "+
					"Карты — сумма кабинетов сети, у которых есть баланс; движок без метода отвечает no_method и не подставляет ноль. "+
					"Вызывающий без режима только чтения сначала синхронизирует снимок. Доступ только для чтения получает сохранённый снимок и партнёра не вызывает. "+
					"При скрытом profit карты баланса не отдаются. Нужен раздел integrations_balance."),
			docOf("Живий баланс однієї мережі в партнерки.",
				"Невідома мережа і мережа, яку викликач не бачить, відповідають 404 not found. 404 з кодом no_method, якщо в рушія немає балансу; 409 за вимкненої інтеграції, без токена або без майданчика; 502 з params.partner_status (auth_error, format_changed, platform_error, stale) при невдалому синку. "+
					"Мапи — сума кабінетів мережі, у яких є баланс; рушій без методу відповідає no_method і не підставляє нуль. "+
					"Викликач без режиму лише для читання спочатку синхронізує знімок. Доступ лише для читання отримує збережений знімок і партнера не викликає. "+
					"За прихованого profit мапи балансу не віддаються. Потрібен розділ integrations_balance.")).
			withResponse(map[string]any{"network_id": "3", "driver_id": "affise", "status": "ok",
				"balance": map[string]any{"USD": 1250.5}, "hold": map[string]any{"USD": 300}, "available": map[string]any{"USD": 950.5}}),
		"GET /api/partners/{id}/offers": cookieDoc("get_partner_offers",
			docOf("Partner offer list of one network.",
				"Loads on demand. Only id, title and status. An unknown network and a network the caller may not see answer 404 not found."),
			docOf("Список офферов партнёрки одной сети.",
				"По кнопке. Только id, название и статус. Неизвестная сеть и сеть, которую вызывающий не видит, отвечают 404 not found."),
			docOf("Список оферів партнерки однієї мережі.",
				"За кнопкою. Лише id, назва та статус. Невідома мережа і мережа, яку викликач не бачить, відповідають 404 not found.")).
			withResponse(map[string]any{"network_id": "3", "driver_id": "affise",
				"rows": []map[string]any{{"id": 902, "title": "Example", "status": "active"}}}),
	}
}
