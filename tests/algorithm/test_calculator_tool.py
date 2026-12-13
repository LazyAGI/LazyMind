from __future__ import annotations

import json

import pytest

from lazyllm.tools.agent import ToolExecutionError
from lazyllm.tools.agent.toolsManager import ToolManager

from lazymind.chat.engine.tools.calculator import calculator
from lazymind.chat.engine.tools.infra import safe_evaluate_expression


class TestSafeCalculator:
    def test_basic_arithmetic(self):
        result = calculator('(12 * 13) / 6')
        assert result == '26'

    def test_math_functions_and_constants(self):
        result = calculator('sqrt(2) + sin(pi / 2)')
        assert abs(float(result) - (2 ** 0.5 + 1.0)) < 1e-9

    def test_tool_manager_wraps_formatted_result(self):
        result = ToolManager([calculator])({
            'function': {
                'name': 'calculator',
                'arguments': json.dumps({'expression': '17*23'}),
            },
        })[0]

        assert result == {'ok': True, 'value': '391'}

    def test_rejects_code_execution(self):
        for expression in (
            '__import__(\'os\').getcwd()',
            'open(\'/etc/passwd\').read()',
            '().__class__',
            'lambda: 1',
            '[x for x in (1,)]',
        ):
            with pytest.raises(ToolExecutionError):
                calculator(expression)

    def test_rejects_empty_expression(self):
        with pytest.raises(ToolExecutionError, match='expression is required'):
            calculator('   ')

    def test_batch_checks_keep_the_other_numeric_results_when_an_expression_is_invalid(self):
        result = ToolManager([calculator])({
            'function': {'name': 'calculator', 'arguments': json.dumps({
                'expressions': ['(.6225/.3775)**2', '2 + 4/2', 'open(1)', 'exp(1)'],
            })},
        })[0]
        assert result['ok']
        items = result['value']['results']
        assert [item.get('value') for item in items][1:3] == ['4', None]
        assert items[2]['error']
        assert abs(float(items[0]['value']) - float(items[3]['value'])) < 0.001

    def test_matrix_power_checks_actual_composition_through_tool_manager(self):
        result = ToolManager([calculator])({
            'function': {'name': 'calculator', 'arguments': json.dumps({
                'matrix': [[1.5, 0.1], [0.1, 0.5]], 'power': 10,
            })},
        })[0]
        assert result['ok']
        value = result['value']
        assert value['row_sums'] == pytest.approx([67.0277978976, 6.6377802976])
        assert value['column_sums'] == pytest.approx(value['row_sums'])
        assert value['max_absolute_row_sum'] == pytest.approx(67.0277978976)

    def test_matrix_product_distinguishes_signed_sums_from_norms(self):
        value = calculator(matrix=[[2, -3]], multiply_by=[[1, 0], [0, 1]])
        assert value['matrix'] == [[2, -3]]
        assert value['row_sums'] == [-1]
        assert value['column_sums'] == [2, -3]
        assert value['max_absolute_row_sum'] == 5
        assert value['max_absolute_column_sum'] == 3
        gradient = calculator(matrix=[[0.5, 1.5]], multiply_by=[[8], [-4]])
        assert gradient['matrix'] == [[-2]]

    @pytest.mark.parametrize('arguments', [
        {'matrix': [[1], [2, 3]]},
        {'matrix': [[True]]},
        {'matrix': [[float('inf')]]},
        {'matrix': [[1e200]], 'power': 2},
        {'matrix': [[1, 2]], 'power': 2},
        {'matrix': [[1, 2]], 'multiply_by': [[3, 4]]},
        {'matrix': [[1]], 'power': 65},
        {'matrix': [[1]], 'power': 2, 'expressions': ['1']},
    ])
    def test_matrix_rejects_invalid_inputs(self, arguments):
        with pytest.raises(ToolExecutionError):
            calculator(**arguments)

    def test_tool_manager_rejects_matrix_boolean_entries_and_exponents(self):
        result = ToolManager([calculator])([
            {'function': {'name': 'calculator', 'arguments': json.dumps(args)}}
            for args in ({'matrix': [[True]]}, {'matrix': [[1]], 'power': True})
        ])
        assert all(not item['ok'] for item in result)


@pytest.mark.parametrize(
    ('expression', 'expected'),
    [
        ('2 + 3 * 4', 14),
        ('2 ** 10', 1024),
        ('factorial(5)', 120),
    ],
)
def test_safe_evaluate_cases(expression, expected):
    assert safe_evaluate_expression(expression) == expected
