// 个股研究、研究笔记、盘后简报。

// P10-A3：按需投研扩展（各部分独立 available）
export type ResearchPart<T = unknown> = { available: boolean; cached?: boolean; error?: string; fetchedAt?: string; data?: T }
export type CYQBucket = { price: number; weight: number }
export type CYQData = { asOf: string; days: number; windowTurnover: number; price: number; profitRatio: number; avgCost: number; cost90Low: number; cost90High: number; cost70Low: number; cost70High: number; concentration90: number; concentration70: number; peakPrice: number; buckets: CYQBucket[]; window: number; turnoverSource: string; note: string }
export type ResearchReport = { date: string; title: string; org: string; rating?: string; type?: string; author?: string; url?: string; eps?: (number | null)[] }
export type ResearchConsensus = { windowDays: number; orgs: number; caution: boolean; years: { year: number; eps: number; min: number; max: number; orgs: number }[] }
export type ResearchReports = { source: 'eastmoney' | 'sina'; items: ResearchReport[]; consensus?: ResearchConsensus; note?: string }
export type ResearchQA = { id: string; code: string; name?: string; question: string; answer?: string; answerer?: string; questionTime?: string; answerTime?: string }
export type ResearchQAResult = { source: 'cninfo_irm' | 'sse_e'; items: ResearchQA[] }
export type LHBRecord = { date: string; code: string; name?: string; reason?: string; close?: number; changePct?: number; netBuy?: number; buy?: number; sell?: number; turnoverPct?: number; dealAmount?: number; deviation?: string }
export type StockLHB = { days: number; items: LHBRecord[] }
export type CninfoAnnouncement = { id: string; code: string; name: string; title: string; category: string; ts: number; date: string; url: string; pdfUrl?: string }
export type ResearchExtResp = { code: string; parts: { cyq?: ResearchPart<CYQData>; reports?: ResearchPart<ResearchReports>; qa?: ResearchPart<ResearchQAResult>; lhb?: ResearchPart<StockLHB>; announcements?: ResearchPart<CninfoAnnouncement[]> } }
export type MarketLHB = { date: string; source: 'eastmoney' | 'szse'; partial: boolean; total: number; note?: string; items: LHBRecord[] }
export type MacroCN = Record<'socialFinancing' | 'pmi' | 'lpr' | 'treasuryCurve', ResearchPart>
export type ResearchNote = { id: number; target: string; title: string; content: string; tags: string; createdAt: string; updatedAt: string }
export type ResearchBrief = { date: string; sections: { title: string; lines: string[] }[]; narrative?: string; modelError?: string; modelUsed?: boolean; createdAt?: string }
