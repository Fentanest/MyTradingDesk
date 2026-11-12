import type {DeskInstrument,MarketId} from '../types';
import type {DeskLiveAxis,DeskLiveQuoteSnapshot} from './types';
import {toKrQuoteFrame} from './kr';
import {toUsQuoteFrame} from './us';
import {quoteSourceLabel} from './useQuoteOnlyStream';

/** Labels follow the same owner as the displayed price. No event/snapshot is
 * published here and neither validation time nor recv_ts is a trade clock. */
export function displayedQuoteSourceLabel(
 live:DeskLiveQuoteSnapshot|null|undefined,
 polled:Pick<DeskInstrument,'code'|'price'|'quoteFrame'>|undefined,
 market:MarketId,axis?:DeskLiveAxis|null,
):string|null{
 if(live)return quoteSourceLabel(live,market,axis);
 if(polled?.price==null||!Number.isFinite(polled.price)||polled.price<=0)return null;
 const raw=polled.quoteFrame;
 const frame=raw?(market==='kr'?toKrQuoteFrame:toUsQuoteFrame)({...raw,code:polled.code,price:polled.price}):null;
 const supplied=String(raw?.date??'').replace(/^(\d{4})(\d{2})(\d{2})$/,'$1-$2-$3');
 const validDate=/^\d{4}-\d{2}-\d{2}$/.test(supplied)&&Number.isFinite(Date.parse(supplied+'T00:00:00Z'))&&new Date(supplied+'T00:00:00Z').toISOString().slice(0,10)===supplied;
 const date=frame?.tradingDate??(validDate?supplied:'');
 return quoteSourceLabel({axis:frame?.axis??null,source:'polled_quote',priceDate:date,quotedAt:frame?.tradeTs!=null?frame.tradeTs*1000:null},market,axis);
}
