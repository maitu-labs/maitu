package job

import (
	"slices"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// 盯盘告警订阅的主题：A 股、美股、加密各一套写法，价格告警与组合告警共用 alertTopic。
// 价格告警认美股、不挑类别；组合告警没有美股，不认识的类别不订阅；加密都要在已配置的交易对里。
func TestAlertTopicsAcrossMarkets(t *testing.T) {
	crypto := NewCryptoSyncer(nil, []ds.KlineSource{nil}, []string{"BTCUSDT"}, nil, 0)
	engine := &AlertEngine{hub: &LiveQuoteHub{crypto: crypto}}
	cases := []struct {
		name, kind, code string
		price            string // 价格告警订阅的主题，空表示不订阅
		composite        string // 组合告警订阅的主题
	}{
		{"A 股个股", "stock", "600519", "quote:stock:600519", "quote:stock:600519"},
		{"场内基金", "fund", "510300", "quote:fund:510300", "quote:fund:510300"},
		{"A 股指数", "index", "sh000300", "quote:index:sh000300", "quote:index:sh000300"},
		{"美股", "us", "AAPL", "us:quote:AAPL", ""},
		{"美股带点的代码", "us", "BRK.B", "us:quote:BRK.B", ""},
		{"加密", "crypto", "BTCUSDT", "crypto:BTCUSDT", "crypto:BTCUSDT"},
		{"没有配置的交易对", "crypto", "DOGEUSDT", "", ""},
		{"不认识的类别", "bond", "019547", "quote:bond:019547", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, metric := range []string{"price", "change_pct"} {
				price := store.PriceAlert{ID: 1}
				price.Kind, price.Code, price.Metric = c.kind, c.code, metric
				var got []string
				for topic, rules := range engine.alertTopics([]store.PriceAlert{price}, nil) {
					if len(rules.alerts) != 1 || len(rules.composites) != 0 {
						t.Fatalf("%s 的规则不对：%+v", topic, rules)
					}
					got = append(got, topic)
				}
				if want := topicList(c.price); !slices.Equal(got, want) {
					t.Errorf("价格告警（%s）订阅 %v，应为 %v", metric, got, want)
				}

				condition := store.AlertCondition{Kind: c.kind, Code: c.code, Metric: metric}
				got = nil
				for topic := range engine.alertTopics(nil, []store.CompositeAlert{{ID: 2, Enabled: true, Conditions: []store.AlertCondition{condition}}}) {
					got = append(got, topic)
				}
				if want := topicList(c.composite); !slices.Equal(got, want) {
					t.Errorf("组合告警（%s）订阅 %v，应为 %v", metric, got, want)
				}
			}
		})
	}

	// 没接行情总线时：价格告警不订加密，组合告警照订（原来就是这样）。
	bare := &AlertEngine{}
	price := store.PriceAlert{ID: 1}
	price.Kind, price.Code, price.Metric = "crypto", "BTCUSDT", "price"
	if got := bare.alertTopics([]store.PriceAlert{price}, nil); len(got) != 0 {
		t.Errorf("没接行情总线时价格告警不该订加密：%v", got)
	}
	if got := bare.compositeTopics([]store.CompositeAlert{{ID: 2, Enabled: true, Conditions: []store.AlertCondition{{Kind: "crypto", Code: "BTCUSDT", Metric: "price"}}}}); len(got["crypto:BTCUSDT"]) != 1 {
		t.Errorf("没接行情总线时组合告警仍订加密：%v", got)
	}
}

// 订阅的主题要和行情总线推送的主题对得上，否则告警静默不触发。
func TestAlertTopicsMatchPublishedTopics(t *testing.T) {
	if code, ok := IsUSQuoteTopic(alertTopic("us", "AAPL")); !ok || code != "AAPL" {
		t.Errorf("美股主题不能被行情总线识别：%q %v", code, ok)
	}
	hub := &LiveQuoteHub{}
	if keys := hub.cryptoTopicKeysLocked("binance", "spot", "BTCUSDT"); !slices.Contains(keys, alertTopic("crypto", "BTCUSDT")) {
		t.Errorf("加密主题不在推送的主题里：%v", keys)
	}
}

func topicList(topic string) []string {
	if topic == "" {
		return nil
	}
	return []string{topic}
}
