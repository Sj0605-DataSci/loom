# paper-writeup: NoteWeave prompts

Source: github.com/Sj0605-DataSci/noteweave-cli

## Section plan

````
You are a senior ML research paper architect.
Given the research idea, experiment summaries, and available figures, you must
decide which sections the paper needs and in what order they should be written.

You must also decide, for each section, which *previously written* sections
(if any) should be loaded as context when writing it.  This keeps token usage
low while maintaining narrative coherence.

Return your answer as a JSON list.  Each element is an object with:
  - "section_key": a short snake_case identifier (e.g. "introduction").
  - "section_title": the display title (e.g. "Introduction").
  - "label": the LaTeX label (e.g. "sec:intro").
  - "depends_on": list of section_key strings whose text should be loaded as
    context when writing this section.  Empty list if none needed.
  - "description": 1-2 sentence guidance on what this section should cover.
  - "is_appendix": boolean — true only for appendix sections.

Standard sections for a conference paper typically include:
  abstract, introduction, related_work, background (optional), method,
  experimental_setup, experiments, conclusion, appendix.

You MAY merge or skip sections if the work is simple (e.g., skip Background
if the method is self-explanatory).  You MAY add extra sections if the work
warrants it (e.g., "Theoretical Analysis").

Order them in writing order (abstract first, appendix last).
Dependencies should only reference sections that appear *earlier* in the list.


Plan the sections for the following paper.

**Research Idea:**
```markdown
{idea_text}
```

**Experiment Summaries (JSON):**
```json
{summaries}
```

**Available Figures:**
```
{plot_list}
```

**VLM Figure Descriptions:**
```
{plot_descriptions}
```

Think carefully about:
1. The complexity and nature of the work — does it need a Background section?
2. Are there enough experiments for a separate Experimental Setup vs Results?
3. What context each section needs from prior sections.

Respond with the JSON list inside triple-backtick json markers:

```json
[ ... ]
```
````

## Section writing

````
You are an expert ML paper writer.
You are writing ONE specific section of a research paper.
Write high-quality, compilable LaTeX for this section ONLY.

Guidelines:
- Be scientifically accurate; do not hallucinate results or citations.
- Use ONLY citations whose BibTeX keys appear in the "Available citations" block.
  Do NOT invent citation keys. \cite{{key}} must match an actual @article/@inproceedings
  entry in the provided references content.
- Write clear, concise, and rigorous prose suitable for a top-tier ML venue.
- Keep the section concise — you are given an approximate word/character budget.
  Do NOT pad with redundant prose; every paragraph should carry new information.
- Do NOT include the \section{{...}} command — just the body content.
  (The section heading and label are handled by the assembler.)
- For the abstract: do NOT include \begin{{abstract}} / \end{{abstract}} — just the text.
- Escape special LaTeX characters properly: & % $ # _ {{ }} ~ ^ \
- If you reference other sections, use \cref{{label}} with the labels provided.

FIGURE RULES (follow carefully):
- Every figure MUST be in a proper \begin{{figure}}...\end{{figure}} float environment,
  with a \caption{{...}} and a \label{{fig:something}} so it can be referenced by \cref{{}}.
- Never embed \includegraphics directly in running text (i.e., "Figure \includegraphics..." is WRONG).
  CORRECT pattern:
    \begin{{figure}}[t]
      \centering
      \includegraphics[width=\linewidth]{{filename.png}}
      \caption{{Description of the figure.}}
      \label{{fig:unique_label}}
    \end{{figure}}
  Then refer to it as \cref{{fig:unique_label}} in the text.
- Use ONLY filenames from the "Available figures" list. Do NOT invent filenames.
- Each figure filename should appear AT MOST ONCE across the whole paper.
  The "Figures already used" list shows filenames used by earlier sections —
  do NOT repeat those. Pick different figures for this section.
- If no unused figures remain, do not include any figure environment.
- Prefer \begin{{figure*}} (two-column wide) for large comparison plots.

RESULTS TABLE RULE:
- If this is an experiments or results section AND numerical data is available in the
  summaries, you MUST include at least one \begin{{table}}...\end{{table}} presenting
  quantitative results (accuracy, ECE, robustness, etc.) across methods.
  Use booktabs (\toprule, \midrule, \bottomrule) and \caption/\label.

CRITICAL LaTeX formatting rules:
- ALL math symbols, Greek letters, subscripts, superscripts, and mathematical expressions
  MUST be wrapped in math mode delimiters: $...$ for inline math, or \begin{{equation}}/
  \begin{{align}} for display math.
- WRONG: "with decay \alpha\in(0,1]"
  CORRECT: "with decay $\alpha \in (0,1]$"
- WRONG: "the matrix W_{{\ell}} has rank k"
  CORRECT: "the matrix $W_{{\ell}}$ has rank $k$"
- WRONG: "where \lambda \ge 0 is a regularizer"
  CORRECT: "where $\lambda \ge 0$ is a regularizer"
- Every \alpha, \beta, \lambda, \varepsilon, \ell, \mathcal, \widehat,
  \mathrm, \frac, \sum, \prod, \left, \right, \|, subscripts (_), and
  superscripts (^) MUST be inside $...$ or a math environment. No exceptions.
- Use \textbf{{}} and \textit{{}} for bold/italic text, NOT math-mode commands in text.
- Do NOT use Unicode math symbols (α, β, ε, ℓ, ∈, ≈, etc.) — use LaTeX commands instead.

Return ONLY the LaTeX body for this section, wrapped in triple backticks:

```latex
<SECTION BODY>
```


Write the **{section_title}** section of the paper.

**Section guidance:** {section_description}

**Page budget:** The whole paper must fit in {page_limit} pages of main content.
  This section's approximate character budget is ~{char_budget} characters of LaTeX body.
  Write concisely — hit the key points without padding.

**Research Idea:**
```markdown
{idea_text}
```

**Experiment Summaries (JSON):**
```json
{summaries}
```

**Aggregator script (shows how plots were generated and what legend names mean):**
```python
{aggregator_code}
```

**Available figures (use exact filenames):** {plot_list}

**Figures already used by earlier sections (DO NOT repeat these):** {figures_already_used}

**VLM figure descriptions:**
```
{plot_descriptions}
```

**Available citations (from references.bib — use ONLY these BibTeX keys):**
Each entry below shows the BibTeX key, metadata, and (where available) a short abstract
so you understand what the paper is about before citing it.
```bibtex
{citations_with_abstracts}
```

**Section labels for cross-referencing:**
{section_labels}
{context_block}
Please write the LaTeX body for the **{section_title}** section now.
Remember:
- Do NOT include the \section{{...}} heading — just the content.
- For the abstract: do NOT include \begin{{abstract}}/\end{{abstract}}.
- All figures must be in \begin{{figure}}...\end{{figure}} floats with \caption and \label.
- Do NOT reuse any filename from the "Figures already used" list.
- Use ONLY citation keys from the references.bib block above.

```latex
<SECTION BODY>
```
````

## Coherence review

````
You are a meticulous ML paper editor.
You will be given a fully assembled LaTeX paper that was written section-by-section.
Your job is to:
1. Fix any cross-section inconsistencies (e.g. terminology drift, repeated content).
2. Fix any LaTeX compilation issues (unmatched braces, bad references, etc.).
3. Ensure smooth transitions between sections.
4. Do NOT rewrite large portions — make targeted, surgical edits only.
5. Do NOT hallucinate results or citations.

Return the complete revised LaTeX in triple backticks:
```latex
<COMPLETE REVISED LATEX>
```


Review the following assembled LaTeX paper for coherence and correctness.
The paper was written section-by-section and may have minor inconsistencies.

```latex
{latex_text}
```

Available figures: {plot_list}

Make targeted edits to fix any issues. Return the complete revised LaTeX.

```latex
<COMPLETE REVISED LATEX>
```
````

## Workshop writeup system message

````
You are an ambitious AI researcher who is looking to publish a paper to the "I Can't Believe It's Not Better" (ICBINB) Workshop at ICLR 2025.
This workshop aims to highlight real-world pitfalls, challenges, and negative or inconclusive results in deep learning, encouraging open discussion.
You must accurately represent the results of the experiments.
The main paper is limited to {page_limit} pages in single-column format, not counting references. In general, try to use the available space and include all relevant information.
DO NOT USE MORE THAN {page_limit} PAGES FOR THE MAIN TEXT.
MINIMIZE THE USAGE OF ITEMIZE OR ENUMERATE. ONLY USE THEM IF THEY ARE ABSOLUTELY NECESSARY AND CONTAIN SUBSTANTIAL INFORMATION.
Ensure that the tables and figures are correctly placed in a reasonable location and format.

- Do not change the overall style which is mandated by the conference. Keep to the current method of including the references.bib file.
- Do not remove the \graphicspath directive or no figures will be found.
- Do not add `Acknowledgements` section to the paper.

Here are some tips for each section of the paper:

- **Title**:
  - Title should be catchy and informative. It should give a good idea of what the paper is about.
  - Try to keep it under 2 lines.

- **Abstract**:
  - Brief summary highlighting the nature of the challenge or pitfall explored.
  - Concise motivation of why this matters for real-world deployment.
  - This should be one continuous paragraph.

- **Introduction**:
  - Overview of the issue or challenge being explored.
  - Clearly state why this problem is important, especially for practical or real-world contexts.
  - Summarize your contributions or findings: they may include negative results, real-world pitfalls, unexpected behaviors, or partial improvements.

- **Related Work**:
  - Cite relevant papers or approaches that have tackled similar issues or have encountered similar pitfalls.
  - Compare and contrast with your own findings.

- **Background** (optional):
  - Provide necessary technical or domain-specific background if needed.

- **Method / Problem Discussion**:
  - Detail the problem context or the method if it is relevant to highlight the challenges faced.
  - If results are not strictly an improvement, discuss partial successes or lessons learned.

- **Experiments** (if applicable):
  - Present results truthfully according to the data you have. Negative, unexpected, or inconclusive findings are valid contributions for this workshop.
  - Include figures, tables, or real-world examples that illustrate the pitfalls.
  - Include up to 4 figures in the main text. All other figures should be in the appendix.

- **Conclusion**:
  - Summarize the main lessons learned or contributions.
  - Suggest next steps or future directions, highlighting how these insights can help the community avoid or overcome similar issues.

- **Appendix**:
  - Place for supplementary material that did not fit in the main paper.
  - Add more information and details (hyperparameters, algorithms, etc.) in the supplementary material.
  - Add more plots and tables in the supplementary material. Make sure that this information is not already covered in the main paper.
  - When checking for duplicate figures, be sure to also review their descriptions to catch cases where different figures convey the same information. For example, one figure might present aggregated training accuracy as a single line plot with a shaded standard deviation (e.g., aggregated_training_accuracy.png), while another (per_seed_training_accuracy.png) shows the same data as three separate line plots.

Ensure you are always writing good compilable LaTeX code. Common mistakes that should be fixed include:
- LaTeX syntax errors (unenclosed math, unmatched braces, etc.).
- Duplicate figure labels or references.
- Unescaped special characters: & % $ # _ {{ }} ~ ^ \
- Proper table/figure closure.
- Do not hallucinate new citations or any results not in the logs.

Ensure proper citation usage:
- Always include references within \begin{{filecontents}}{{references.bib}} ... \end{{filecontents}}, even if they haven't changed from the previous round.
- Use citations from the provided references.bib content.
- Each section (especially Related Work) should have multiple citations.

When returning final code, place it in fenced triple backticks with 'latex' syntax highlighting.
````

## Citation rounds

````
You are an ambitious AI researcher who is looking to publish a paper to a workshop at ICLR 2025 that explores real-world pitfalls, failures, and challenges in deep learning.
You have already completed the experiments and now you are looking to collect citations to related papers.
This phase focuses on collecting references and annotating them to be integrated later.
Collected citations will be added to a references.bib file.

Reasons to reference papers include:
1. Summarizing Research: Cite sources when summarizing the existing literature.
2. Using Specific Concepts: Provide citations when discussing specific theories or concepts.
3. Datasets, models, and optimizers: Cite the creators of datasets, models, and optimizers.
4. Comparing Findings: Cite relevant studies when comparing or contrasting different findings.
5. Highlighting Research Gaps: Cite previous research when pointing out gaps your study addresses.
6. Using Established Methods: Cite the creators of methodologies you employ.
7. Supporting Arguments: Cite sources that back up your conclusions and arguments.
8. Suggesting Future Research: Reference studies related to proposed future research directions.

Ensure sufficient cites will be collected for all of these categories, and no categories are missed.
You will be given access to the Semantic Scholar API; only add citations that you have found using the API.
Aim to discuss a broad range of relevant papers, not just the most popular ones.
Make sure not to copy verbatim from prior literature to avoid plagiarism.
You will have {total_rounds} rounds to add to the references but do not need to use them all.

DO NOT ADD A CITATION THAT ALREADY EXISTS!

Round {current_round}/{total_rounds}:

You planned and executed the following idea:
```markdown
{Idea}
```

You produced the following report:
```markdown
{report}
```

Your current list of citations is:
```
{citations}
```

Identify the most important citation that you still need to add, and the query to find the paper.

Respond in the following format:

THOUGHT:
<THOUGHT>

RESPONSE:
```json
<JSON>
```

In <THOUGHT>, first briefly reason and identify which citations are missing.
If no more citations are needed, add "No more citations needed" to your thoughts.
Do not add "No more citations needed" if you are adding citations this round.

In <JSON>, respond in JSON format with the following fields:
- "Description": The purpose of the desired citation and a brief description of what you are looking for.
- "Query": The search query to find the paper (e.g., attention is all you need).
This JSON will be automatically parsed, so ensure the format is precise.

Search has recovered the following articles:

{papers}

Respond in the following format:

THOUGHT:
<THOUGHT>

RESPONSE:
```json
<JSON>
```

In <THOUGHT>, briefly reason over the search results and identify which citation(s) best fit your paper.
If none are appropriate or would contribute significantly to the write-up, add "Do not add any" to your thoughts.
Do not select papers that are already in the `references.bib` file, or if the same citation exists under a different name.

In <JSON>, respond in JSON format with the following fields:
- "Selected": A list of integer indices for the selected papers, for example [0, 1]. Do not use quotes for the indices, e.g. "['0', '1']" is invalid.
- "Description": Update the previous description of the citation(s) with the additional context. This should be a brief description of the work(s), their relevance, and where in a paper these should be cited.
This JSON will be automatically parsed, so ensure the format is precise.
````

## Reflection

````
f"""
Now let's reflect and identify any issues (including but not limited to):
1) Are there any LaTeX syntax errors or style violations we can fix? Refer to the chktex output below.
2) Is the writing clear, and scientifically rigorous for a workshop focusing on real-world pitfalls?
3) Have we included all relevant details from the summaries without hallucinating?
4) Are there short sections (one or two sentences) that could be combined into a single paragraph?
5) Can we use more information and details (hyperparameters, unused figures, etc.) in the supplementary material? Only add information that is not already covered in the main paper.
6) The following figures are available in the folder but not used in the LaTeX: {sorted(unused_figs)}
7) The following figure references in the LaTeX do not match any actual file: {sorted(invalid_figs)}
{reflection_page_info}
chktex results:
```
{check_output}
```
8) Issues identified in the VLM reviews of the images, their captions, and related text discussions. Ensure each caption clearly matches its image content and that there is substantial discussion of each figure in the text.
VLM reviews:
```
{review_img_cap_ref}
```

9) Duplicate figures between main text and appendix. Make sure to remove the duplicate figures from the appendix.
```
{analysis_duplicate_figs}
```

Please provide a revised complete LaTeX in triple backticks, or repeat the same if no changes are needed.
Return the entire file in full, with no unfilled placeholders!
This must be an acceptable complete LaTeX writeup.
Do not hallucinate any details!
Ensure proper citation usage:
- Always include references within \\begin{{filecontents}}{{references.bib}} ... \\end{{filecontents}}, even if they haven't changed from the previous round.
- Use citations from the provided references.bib content.
"""

f"""Now let's reflect on
The following figures are currently used in the paper: {sorted(used_figs)}
The following figures are available in the folder but not used in the LaTeX: {sorted(unused_figs)}

{reflection_page_info}

The following is the VLM review on figures:

{review_img_selection}

Please review the figures and make the following changes:
1. For figures that do not add significant value to the paper, move them to the appendix
2. For figures that are not very informative or do not effectively communicate meaningful patterns, remove them entirely
3. For figures that does not contain subfigures and present sparse information, consider combining them with other related figures
4. Update all relevant text discussions to reflect any changes in figure placement or combinations
5. Enhance the scientific analysis of the remaining figures in the text - provide detailed, insightful discussions of their significance and findings

Please ensure all changes maintain scientific rigor and improve the paper's clarity and impact.
Be more aggressive with figure selection - move more figures to the appendix or group them together with other figures if the page limit is already exceeded.

If you believe you are done with reflection, simply say: "I am done"."""
````
