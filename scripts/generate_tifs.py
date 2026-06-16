"""
Generate two ACATS Transfer Initiation Forms for the Replay demo.

Both forms are identical except for the transfer ID encoded in the
filename and the receiving account reference. They serve as visual
props — the front desk UI reads the filename to dispatch the right
workflow.

Usage:
    python3 generate_tifs.py

Output:
    ~/acats-demo/cmd/frontdesk/static/TIF-ACATS-TRF-8847.pdf
    ~/acats-demo/cmd/frontdesk/static/TIF-ACATS-TRF-8848.pdf
"""

import os
from reportlab.lib.pagesizes import letter
from reportlab.lib.units import inch
from reportlab.lib.styles import getSampleStyleSheet, ParagraphStyle
from reportlab.lib.enums import TA_LEFT, TA_CENTER
from reportlab.lib.colors import HexColor, black, white
from reportlab.platypus import (
    SimpleDocTemplate, Paragraph, Spacer, Table, TableStyle, PageBreak
)


# ---- Demo-stable values ----

RECEIVING_FIRM = "ABC Private Trust Company"
DELIVERING_FIRM = "Charles Schwab & Co., Inc."
CUSTOMER = "Margaret Chen"

DELIVERING_ACCOUNT_NUMBER = "ACCT-DLV-4471"
DELIVERING_ACCOUNT_TYPE = "Individual Trust Account"
DELIVERING_TAX_ID = "XXX-XX-4521"
DELIVERING_CONTACT = "Schwab ACATS Operations"
DELIVERING_PHONE = "(877) 752-7338"
DELIVERING_ADDRESS = "2423 E Lincoln Dr, Phoenix, AZ 85016"

RECEIVING_ACCOUNT_NUMBER = "ACCT-RCV-8923"
PORTFOLIO_NAME = "Chen Family Trust — Growth"

ASSETS = [
    ("037833100", "Apple Inc.", "AAPL"),
    ("594918104", "Microsoft Corporation", "MSFT"),
    ("02079K305", "Alphabet Inc.", "GOOGL"),
    ("023135106", "Amazon.com Inc.", "AMZN"),
    ("30303M102", "Meta Platforms Inc.", "META"),
    ("88160R101", "Tesla Inc.", "TSLA"),
    ("67066G104", "NVIDIA Corporation", "NVDA"),
    ("46625H100", "JPMorgan Chase & Co.", "JPM"),
    ("060505104", "Bank of America Corp.", "BAC"),
    ("438516106", "Honeywell International", "HON"),
    ("17275R102", "Cisco Systems Inc.", "CSCO"),
    ("166764100", "Chevron Corporation", "CVX"),
    ("931142103", "Walmart Inc.", "WMT"),
    ("478160104", "Johnson & Johnson", "JNJ"),
    ("R144000A1", "Privatus Holdings Inc.", "PRVT1"),
    ("R144000B2", "Meridian Capital Pre-IPO", "PRVT2"),
    ("R144000C3", "Cascade Ventures LLC", "PRVT3"),
]


# ---- Styling ----

NAVY = HexColor("#1a3a5c")
LIGHT_GRAY = HexColor("#f0f0f0")
BORDER_GRAY = HexColor("#888888")

styles = getSampleStyleSheet()

style_title = ParagraphStyle(
    "Title", parent=styles["Heading1"],
    fontName="Helvetica-Bold", fontSize=22, textColor=NAVY,
    spaceAfter=4, leading=26
)
style_h2 = ParagraphStyle(
    "H2", parent=styles["Heading2"],
    fontName="Helvetica-Bold", fontSize=11, textColor=NAVY,
    spaceAfter=2, leading=13
)
style_label = ParagraphStyle(
    "Label", parent=styles["Normal"],
    fontName="Helvetica", fontSize=7, textColor=HexColor("#555555"),
    leading=9
)
style_value = ParagraphStyle(
    "Value", parent=styles["Normal"],
    fontName="Helvetica-Bold", fontSize=9, textColor=black,
    leading=11
)
style_body = ParagraphStyle(
    "Body", parent=styles["Normal"],
    fontName="Helvetica", fontSize=8, textColor=black,
    leading=10, alignment=TA_LEFT
)
style_warning = ParagraphStyle(
    "Warning", parent=styles["Normal"],
    fontName="Helvetica-Bold", fontSize=9, textColor=HexColor("#aa0000"),
    leading=11
)
style_check_off = ParagraphStyle(
    "CheckOff", parent=styles["Normal"],
    fontName="Helvetica", fontSize=9, leading=12
)
style_check_on = ParagraphStyle(
    "CheckOn", parent=styles["Normal"],
    fontName="Helvetica-Bold", fontSize=9, leading=12
)


def field_cell(label, value):
    """Render a label-over-value cell for the form."""
    return [
        Paragraph(label.upper(), style_label),
        Paragraph(value or "&nbsp;", style_value),
    ]


def checkbox(text, checked=False):
    mark = "☑" if checked else "☐"
    style = style_check_on if checked else style_check_off
    return Paragraph(f"{mark} {text}", style)


# ---- Page builders ----

def build_page1(transfer_id):
    """Cover page: title + instructions."""
    elements = []
    elements.append(Paragraph("Transfer Initiation Form (TIF)", style_title))
    elements.append(Spacer(1, 0.4 * inch))

    instr_data = [
        [Paragraph("<b>1</b><br/><font size=7>COMPLETE<br/>FORM</font>", style_body),
         Paragraph(
             "<b>INSTRUCTIONS</b><br/><br/>"
             "Complete this form, along with any additional documents, to "
             "transfer account assets to the new custodian/trustee. Failure "
             "to fully complete the form(s) or attach appropriate documents "
             "and any other documentation required by the delivering custodian "
             "may result in a delay in the processing of your request for which "
             "the new custodian/trustee cannot be held accountable.<br/><br/>"
             "<b>MAKE SURE YOU:</b><br/>"
             "&nbsp;&nbsp;☑ Complete <b>ALL</b> required fields on this form<br/>"
             "&nbsp;&nbsp;☑ Obtain <b>ALL REQUIRED SIGNATURES</b> and "
             "<b>SOCIAL SECURITY NUMBERS/TIN</b> by the required people<br/>"
             "&nbsp;&nbsp;☑ Affix the <b>MEDALLION GUARANTEE STAMP</b> on this form<br/>"
             "&nbsp;&nbsp;☑ Include a copy of the customer's <b>MOST RECENT STATEMENT</b>",
             style_body)],
    ]
    instr_table = Table(instr_data, colWidths=[0.8 * inch, 5.5 * inch])
    instr_table.setStyle(TableStyle([
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("BOX", (1, 0), (1, 0), 0.5, BORDER_GRAY),
        ("BACKGROUND", (1, 0), (1, 0), HexColor("#fafafa")),
        ("LEFTPADDING", (1, 0), (1, 0), 12),
        ("RIGHTPADDING", (1, 0), (1, 0), 12),
        ("TOPPADDING", (1, 0), (1, 0), 12),
        ("BOTTOMPADDING", (1, 0), (1, 0), 12),
    ]))
    elements.append(instr_table)
    elements.append(Spacer(1, 0.4 * inch))

    submit_data = [
        [Paragraph("<b>2</b><br/><font size=7>SUBMIT<br/>FORM</font>", style_body),
         Paragraph(f"Clearing through <b>{RECEIVING_FIRM}</b><br/><br/>"
                   "<b>CLEARING NUMBER 4521</b>", style_body)],
    ]
    submit_table = Table(submit_data, colWidths=[0.8 * inch, 5.5 * inch])
    submit_table.setStyle(TableStyle([
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("LEFTPADDING", (1, 0), (1, 0), 12),
    ]))
    elements.append(submit_table)
    elements.append(Spacer(1, 0.3 * inch))

    next_data = [
        [Paragraph("<b>3</b><br/><font size=7>TRANSFER<br/>STATUS</font>", style_body),
         Paragraph(
             "<b>WHAT HAPPENS NEXT?</b><br/><br/>"
             f"{RECEIVING_FIRM} will process your transfer request in a timely "
             "manner. Time frames for completion of transfers vary depending on "
             "types of assets to be transferred and the delivering Firm's agent "
             "in the Automated Customer Account Transfer Service (ACATS). Please "
             "reference the Pending Transfer screen to obtain a recent status on "
             "your transfer.", style_body)],
    ]
    next_table = Table(next_data, colWidths=[0.8 * inch, 5.5 * inch])
    next_table.setStyle(TableStyle([
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("LEFTPADDING", (1, 0), (1, 0), 12),
    ]))
    elements.append(next_table)
    elements.append(Spacer(1, 1.5 * inch))

    elements.append(Paragraph(
        f"<font size=7 color='#888888'>page 1 of 3 &nbsp;&nbsp; "
        f"Transfer ID: <b>{transfer_id}</b></font>", style_body))

    return elements


def build_page2(transfer_id):
    """Main form page: account info, transfer type, signatures."""
    elements = [PageBreak()]
    elements.append(Paragraph("Transfer Initiation Form (TIF)", style_title))
    elements.append(Spacer(1, 0.1 * inch))
    elements.append(Paragraph(
        "FORMS THAT ARE INCOMPLETE WILL BE RETURNED TO THE SENDER & DELAY TRANSFERS.",
        style_warning))
    elements.append(Spacer(1, 0.15 * inch))

    # Receiving + Delivering side by side
    receiving_inner = [
        [Paragraph(f"<b>RECEIVING ACCOUNT INFORMATION</b><br/>"
                   f"<font size=7>at {RECEIVING_FIRM}</font>", style_h2)],
        field_cell("Account Number", RECEIVING_ACCOUNT_NUMBER),
        field_cell("Account Name", CUSTOMER),
        field_cell("Portfolio Name", PORTFOLIO_NAME),
        [Paragraph("<b>RECEIVING ACCOUNT TYPE</b>", style_label)],
        [checkbox("Single", False)],
        [checkbox("Joint", False)],
        [checkbox("Trust", True)],
        [checkbox("Estate", False)],
        [checkbox("IRA", False)],
        [checkbox("Roth IRA", False)],
        [checkbox("Other", False)],
    ]
    receiving_table = Table(receiving_inner, colWidths=[3.0 * inch])
    receiving_table.setStyle(TableStyle([
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 2),
    ]))

    delivering_inner = [
        [Paragraph("<b>DELIVERING ACCOUNT INFORMATION</b><br/>"
                   "<font size=7>(transferring \"from\")</font>", style_h2)],
        field_cell("Firm Name", DELIVERING_FIRM),
        field_cell("Account Name", CUSTOMER),
        field_cell("Account Number", DELIVERING_ACCOUNT_NUMBER),
        field_cell("Delivering Account Type", DELIVERING_ACCOUNT_TYPE),
        field_cell("SS# or Tax ID #", DELIVERING_TAX_ID),
        field_cell("Contact Name", DELIVERING_CONTACT),
        field_cell("Contact Telephone", DELIVERING_PHONE),
        field_cell("Overnight Address of Firm", DELIVERING_ADDRESS),
        [Paragraph("<font size=7><i>NOTE: A complete copy of the account's "
                   "most recent statement must be included with this form to "
                   "have the assets transfer.</i></font>", style_body)],
    ]
    delivering_table = Table(delivering_inner, colWidths=[3.0 * inch])
    delivering_table.setStyle(TableStyle([
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 2),
    ]))

    side_by_side = Table(
        [[receiving_table, delivering_table]],
        colWidths=[3.2 * inch, 3.2 * inch],
    )
    side_by_side.setStyle(TableStyle([
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("BOX", (0, 0), (0, 0), 0.5, BORDER_GRAY),
        ("BOX", (1, 0), (1, 0), 0.5, BORDER_GRAY),
        ("LEFTPADDING", (0, 0), (-1, -1), 6),
        ("RIGHTPADDING", (0, 0), (-1, -1), 6),
        ("TOPPADDING", (0, 0), (-1, -1), 6),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 6),
    ]))
    elements.append(side_by_side)
    elements.append(Spacer(1, 0.15 * inch))

    # Transfer Type / Mutual Fund / Transaction Explanation row
    transfer_type = [
        [Paragraph("<b>TRANSFER TYPE</b><br/><font size=7>check one</font>", style_h2)],
        [checkbox("Full Account Transfer-in-Kind", True)],
        [checkbox("Full Account Liquidation", False)],
        [checkbox("Other (Complete Liquidation/In-Kind Worksheet)", False)],
    ]
    transfer_type_t = Table(transfer_type, colWidths=[2.0 * inch])
    transfer_type_t.setStyle(TableStyle([
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 2),
    ]))

    mutual_fund = [
        [Paragraph("<b>MUTUAL FUND DIVIDEND<br/>& CAPITAL GAIN OPTIONS</b>"
                   "<br/><font size=7>check one</font>", style_h2)],
        [checkbox("Reinvest Both", True)],
        [checkbox("Dividend Cash/Capital Gains Reinvest", False)],
        [checkbox("Cash Both", False)],
    ]
    mutual_fund_t = Table(mutual_fund, colWidths=[2.2 * inch])
    mutual_fund_t.setStyle(TableStyle([
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 2),
    ]))

    explanation = [
        [Paragraph("<b>TRANSACTION EXPLANATION</b>", style_h2)],
        [Paragraph(f"<font size=7><i>Default: Received from "
                   f"{DELIVERING_FIRM}, ACCT {DELIVERING_ACCOUNT_NUMBER}</i></font>",
                   style_body)],
        field_cell("Custom Explanation",
                   f"Received from {DELIVERING_FIRM}, ACCT {DELIVERING_ACCOUNT_NUMBER}"),
    ]
    explanation_t = Table(explanation, colWidths=[2.2 * inch])
    explanation_t.setStyle(TableStyle([
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 2),
    ]))

    options_row = Table(
        [[transfer_type_t, mutual_fund_t, explanation_t]],
        colWidths=[2.1 * inch, 2.3 * inch, 2.3 * inch],
    )
    options_row.setStyle(TableStyle([
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("BOX", (0, 0), (0, 0), 0.5, BORDER_GRAY),
        ("BOX", (1, 0), (1, 0), 0.5, BORDER_GRAY),
        ("BOX", (2, 0), (2, 0), 0.5, BORDER_GRAY),
        ("LEFTPADDING", (0, 0), (-1, -1), 6),
        ("RIGHTPADDING", (0, 0), (-1, -1), 6),
        ("TOPPADDING", (0, 0), (-1, -1), 6),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 6),
    ]))
    elements.append(options_row)
    elements.append(Spacer(1, 0.15 * inch))

    # Agreement
    elements.append(Paragraph(
        "<b>AGREEMENT AND SIGNATURES</b> &nbsp;&nbsp;"
        "I understand that to the extent any assets in my account are not "
        "readily transferable, with or without penalties, such assets may "
        "not be transferred within the time frames required by FINRA Rule "
        "11870 of the Association's Uniform Practice Code or similar rule "
        "of another designated examining authority.",
        style_body))
    elements.append(Spacer(1, 0.1 * inch))

    # Signatures
    sig_data = [
        [Paragraph("CLIENT/TRUSTEE NAME (please print)", style_label),
         Paragraph("CLIENT/TRUSTEE SIGNATURE", style_label),
         Paragraph("DATE", style_label)],
        [Paragraph(f"<b>{CUSTOMER}</b>", style_value),
         Paragraph("<i>/s/ Margaret Chen</i>", style_value),
         Paragraph("<b>" + transfer_id_to_date(transfer_id) + "</b>", style_value)],
    ]
    sig_table = Table(sig_data, colWidths=[2.4 * inch, 2.4 * inch, 1.5 * inch])
    sig_table.setStyle(TableStyle([
        ("BOX", (0, 0), (-1, -1), 0.5, BORDER_GRAY),
        ("INNERGRID", (0, 0), (-1, -1), 0.25, BORDER_GRAY),
        ("LEFTPADDING", (0, 0), (-1, -1), 6),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 6),
        ("TOPPADDING", (0, 0), (-1, -1), 6),
    ]))
    elements.append(sig_table)
    elements.append(Spacer(1, 0.4 * inch))

    elements.append(Paragraph(
        f"<font size=7 color='#888888'>page 2 of 3 &nbsp;&nbsp; "
        f"Transfer ID: <b>{transfer_id}</b></font>", style_body))

    return elements


def build_page3(transfer_id):
    """Liquidation/In-Kind Worksheet — the asset list."""
    elements = [PageBreak()]
    elements.append(Paragraph("Transfer Initiation Form (TIF)", style_title))
    elements.append(Paragraph("Liquidation/In-Kind Worksheet",
                              ParagraphStyle("WSTitle", parent=style_h2,
                                             fontSize=14, spaceAfter=8)))
    elements.append(Paragraph(
        "<i>Use this form when completing a partial transfer of assets in-kind "
        "or liquidating specific assets only. Each worksheet must be signed by "
        "the client(s) and signature guaranteed.</i>", style_body))
    elements.append(Spacer(1, 0.15 * inch))

    # Account header strip
    header_data = [
        [Paragraph(f"<b>RECEIVING:</b> {RECEIVING_ACCOUNT_NUMBER} &nbsp;&nbsp; "
                   f"{CUSTOMER}", style_value),
         Paragraph(f"<b>DELIVERING:</b> {DELIVERING_FIRM} &nbsp;&nbsp; "
                   f"{DELIVERING_ACCOUNT_NUMBER}", style_value)],
    ]
    header_t = Table(header_data, colWidths=[3.2 * inch, 3.2 * inch])
    header_t.setStyle(TableStyle([
        ("BOX", (0, 0), (-1, -1), 0.5, BORDER_GRAY),
        ("INNERGRID", (0, 0), (-1, -1), 0.25, BORDER_GRAY),
        ("BACKGROUND", (0, 0), (-1, 0), LIGHT_GRAY),
        ("LEFTPADDING", (0, 0), (-1, -1), 6),
        ("TOPPADDING", (0, 0), (-1, -1), 4),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 4),
    ]))
    elements.append(header_t)
    elements.append(Spacer(1, 0.15 * inch))

    # Asset table
    table_data = [
        [
            Paragraph("<b>QTY</b>", style_label),
            Paragraph("<b>COST<br/>BASIS</b>", style_label),
            Paragraph("<b>TAX ACQ.<br/>DATE</b>", style_label),
            Paragraph("<b>ASSET ID</b>", style_label),
            Paragraph("<b>SECURITY DESCRIPTION</b>", style_label),
            Paragraph("<b>TICKER</b>", style_label),
            Paragraph("<b>LIQUIDATE</b>", style_label),
            Paragraph("<b>TRANSFER<br/>IN-KIND</b>", style_label),
        ],
    ]
    for cusip, desc, ticker in ASSETS:
        table_data.append([
            Paragraph("<b>ALL</b>", style_value),
            Paragraph("&nbsp;", style_body),
            Paragraph("&nbsp;", style_body),
            Paragraph(cusip, style_value),
            Paragraph(desc, style_body),
            Paragraph(ticker, style_body),
            Paragraph("☐", style_check_off),
            Paragraph("☑", style_check_on),
        ])

    asset_t = Table(
        table_data,
        colWidths=[0.4*inch, 0.55*inch, 0.6*inch, 0.85*inch,
                   2.1*inch, 0.5*inch, 0.55*inch, 0.65*inch],
    )
    asset_t.setStyle(TableStyle([
        ("BOX", (0, 0), (-1, -1), 0.5, BORDER_GRAY),
        ("INNERGRID", (0, 0), (-1, -1), 0.25, BORDER_GRAY),
        ("BACKGROUND", (0, 0), (-1, 0), LIGHT_GRAY),
        ("VALIGN", (0, 0), (-1, -1), "MIDDLE"),
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("RIGHTPADDING", (0, 0), (-1, -1), 4),
        ("TOPPADDING", (0, 0), (-1, -1), 3),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 3),
    ]))
    elements.append(asset_t)
    elements.append(Spacer(1, 0.2 * inch))

    elements.append(Paragraph(
        f"<font size=7 color='#888888'>page 3 of 3 &nbsp;&nbsp; "
        f"Transfer ID: <b>{transfer_id}</b></font>", style_body))

    return elements


def transfer_id_to_date(transfer_id):
    """Different submission dates per transfer for visual variety."""
    return "04/27/2026" if "8847" in transfer_id else "04/28/2026"


def generate_pdf(transfer_id, output_path):
    doc = SimpleDocTemplate(
        output_path,
        pagesize=letter,
        leftMargin=0.6 * inch,
        rightMargin=0.6 * inch,
        topMargin=0.5 * inch,
        bottomMargin=0.5 * inch,
        title=f"Transfer Initiation Form — {transfer_id}",
    )
    elements = []
    elements.extend(build_page1(transfer_id))
    elements.extend(build_page2(transfer_id))
    elements.extend(build_page3(transfer_id))
    doc.build(elements)
    print(f"  Wrote {output_path}")


def main():
    out_dir = os.path.expanduser("~/acats-demo/cmd/frontdesk/static")
    os.makedirs(out_dir, exist_ok=True)

    print("Generating TIFs...")
    for transfer_id in ("ACATS-TRF-8847", "ACATS-TRF-8848"):
        generate_pdf(
            transfer_id,
            os.path.join(out_dir, f"TIF-{transfer_id}.pdf"),
        )
    print("Done.")


if __name__ == "__main__":
    main()
