from __future__ import annotations


def build_statement_history_metric_indexes() -> tuple[list[str], list[str], list[str]]:
    income_index = [
        "Total Revenue",
        "Gross Profit",
        "Operating Income",
        "EBIT",
        "Net Income",
        "Interest Expense",
    ]
    balance_index = [
        "Cash And Cash Equivalents",
        "Accounts Receivable",
        "Current Assets",
        "Total Assets",
        "Current Liabilities",
        "Total Debt",
        "Total Liabilities",
        "Stockholders Equity",
    ]
    cashflow_index = [
        "Operating Cash Flow",
        "Investing Cash Flow",
        "Financing Cash Flow",
        "Capital Expenditure",
        "Free Cash Flow",
        "Changes In Cash",
    ]
    return income_index, balance_index, cashflow_index
